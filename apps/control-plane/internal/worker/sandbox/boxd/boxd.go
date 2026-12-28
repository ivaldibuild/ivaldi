// Package boxd runs each Session's sandbox as a machine on boxd (boxd.sh).
//
// A machine reaches nothing on the internet. The worker connects to an SSH
// server of its own in the machine, through a TCP port that boxd forwards,
// because boxd's SSH accepts only the account's keys.
package boxd

import (
	"cmp"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/boxd/boxdapi"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	// sessionLabel holds the Session's ID, and marks a machine as Ivaldi's.
	sessionLabel = "ivaldi.build/session"
	// snapshotPrefix marks a Sandbox Profile's base as a boxd snapshot's name
	// rather than an OCI image.
	snapshotPrefix = "snapshot:"

	sshUser = "sandbox"
	// sshPort is not 22, which boxd's own SSH uses.
	sshPort = 2222

	// createTimeout covers boxd fetching an image it has not used before.
	createTimeout  = 10 * time.Minute
	cleanupTimeout = 30 * time.Second
	defaultPoll    = 500 * time.Millisecond

	// defaultDuration is a Sandbox Profile's longest, for one without its own.
	defaultDuration = 24 * time.Hour
	// deleteMargin is how long after the Session's end boxd deletes a machine
	// that no worker deleted.
	deleteMargin = 30 * time.Minute

	mib = 1 << 20
	gib = 1 << 30
)

// blocked is the allow-list with nothing on it. An empty list blocks nothing.
var blocked = []string{"none"}

// sizes are the machines that boxd offers, smallest first.
var sizes = []struct {
	vcpu      uint32
	memoryMiB int32
}{{1, 4096}, {2, 8192}, {4, 16384}, {8, 32768}}

//go:embed sshd.sh
var startSSH string

// sshRunning succeeds while the server that sshd.sh started runs.
const sshRunning = `grep -qx sshd "/proc/$(cat /etc/ivaldi-ssh/sshd.pid)/comm"`

// Config is how to reach boxd.
type Config struct {
	// APIURL defaults to DefaultAPIURL.
	APIURL string
	// Org is the boxd organization that owns the machines. Empty is the API
	// key's own.
	Org string
	// Key returns the API key. It is called for every request.
	Key func() (string, error)
	// Refused, unless nil, is called when boxd refuses the key.
	Refused func()
}

// Provider creates and deletes boxd machines.
type Provider struct {
	conn *grpc.ClientConn
	api  boxdapi.BoxdApiClient
	org  string
	poll time.Duration
}

var _ sandbox.Provider = (*Provider)(nil)

// New returns a Provider without calling boxd.
func New(cfg Config) (*Provider, error) {
	if cfg.Key == nil {
		return nil, errors.New("boxd: an API key is required")
	}
	conn, err := connect(cmp.Or(cfg.APIURL, DefaultAPIURL), cfg.Key, cfg.Refused)
	if err != nil {
		return nil, err
	}
	return &Provider{conn: conn, api: boxdapi.NewBoxdApiClient(conn), org: cfg.Org, poll: defaultPoll}, nil
}

// Close ends the connection to boxd's API. It deletes no machine.
func (p *Provider) Close() error { return p.conn.Close() }

// Outbound is blocked: Create fails rather than return a machine that is not.
func (p *Provider) Outbound() string { return workerapi.OutboundBlocked }

// Create starts a machine that accepts key, and deletes it again if any step
// fails.
func (p *Provider) Create(ctx context.Context, spec sandbox.Spec, key ssh.PublicKey) (sandbox.Endpoint, error) {
	if spec.SessionID == "" || key == nil {
		return sandbox.Endpoint{}, errors.New("boxd: a Session and its public key are required")
	}
	ctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	endpoint, err := p.create(ctx, spec, key)
	if err != nil {
		// A create that timed out may still have made the machine.
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer stop()
		return sandbox.Endpoint{}, errors.Join(err, p.deleteSession(cleanup, spec.SessionID))
	}
	return endpoint, nil
}

func (p *Provider) create(ctx context.Context, spec sandbox.Spec, key ssh.PublicKey) (sandbox.Endpoint, error) {
	fail := func(step string, err error) (sandbox.Endpoint, error) {
		return sandbox.Endpoint{}, fmt.Errorf("boxd: %s: %w", step, err)
	}
	id, err := p.start(ctx, spec)
	if err != nil {
		return fail("create machine", err)
	}
	vm, err := p.waitRunning(ctx, id)
	if err != nil {
		return fail("start machine", err)
	}
	if err := check(vm, spec.Profile); err != nil {
		return fail("check machine", err)
	}
	// An idle Session, such as one waiting for a long command, must keep running.
	if _, err := p.api.SetAutoHibernateTimeout(ctx, &boxdapi.SetAutoHibernateTimeoutRequest{VmId: id}); err != nil {
		return fail("turn off hibernation", err)
	}
	hostKey, err := p.startSSH(ctx, id, key)
	if err != nil {
		return fail("start sshd", err)
	}
	port, err := p.api.ExposePort(ctx, &boxdapi.ExposePortRequest{Vm: id, VmPort: sshPort, Protocol: "tcp"})
	if err != nil {
		return fail("forward the SSH port", err)
	}
	if port.GetDns() == "" || port.GetPublicPort() == 0 {
		return fail("forward the SSH port", errors.New("boxd returned no address"))
	}
	return sandbox.Endpoint{
		Instance: sandbox.Instance{ID: id, SessionID: spec.SessionID},
		Address:  net.JoinHostPort(port.GetDns(), strconv.Itoa(int(port.GetPublicPort()))),
		User:     sshUser,
		HostKey:  hostKey,
	}, nil
}

// start creates the machine with outbound traffic blocked.
func (p *Provider) start(ctx context.Context, spec sandbox.Spec) (string, error) {
	lifetime := defaultDuration
	if limit := spec.Profile.MaxDuration; limit != "" {
		d, err := time.ParseDuration(limit)
		if err != nil {
			return "", fmt.Errorf("max_duration: %w", err)
		}
		lifetime = d
	}
	deleteAfter := uint64((lifetime + spec.Waiting + deleteMargin).Seconds())
	// The name is unique in the account, so one Session never gets two machines.
	name := "ivaldi-" + strings.ReplaceAll(strings.ToLower(spec.SessionID), "_", "-")
	labels := map[string]string{sessionLabel: spec.SessionID}
	// boxd refuses a disk size: every machine has 100 GiB. check compares it.
	config := &boxdapi.VmConfig{
		Srf:     &boxdapi.SrfConfig{AutoSuspendTimeoutSecs: new(uint32(0))},
		Network: &boxdapi.NetworkConfig{Ssh: new(false)},
	}

	if snapshot, ok := strings.CutPrefix(spec.Profile.Base, snapshotPrefix); ok {
		snapshot, version, err := parseSnapshot(snapshot)
		if err != nil {
			return "", err
		}
		// A snapshot fixes the size of its machines; check compares it.
		created, err := p.api.CreateVmFromSnapshot(ctx, &boxdapi.CreateVmFromSnapshotRequest{
			Snapshot:        snapshot,
			Version:         version,
			Name:            name,
			Org:             p.org,
			Config:          config,
			Spec:            &boxdapi.MachineSpec{Version: 1, Labels: labels, Isolated: true, Egress: blocked},
			DeleteAfterSecs: &deleteAfter,
		})
		return created.GetVmId(), err
	}

	vcpu, memoryMiB, err := size(spec.Profile)
	if err != nil {
		return "", err
	}
	config.Vcpu, config.MemoryBytes = vcpu, uint64(memoryMiB)*mib
	created, err := p.api.CreateVm(ctx, &boxdapi.CreateVmRequest{
		Name:            name,
		ImageRef:        spec.Profile.Base,
		RestartPolicy:   "always",
		Org:             p.org,
		Isolated:        true,
		Labels:          labels,
		Config:          config,
		DeleteAfterSecs: &deleteAfter,
	})
	if err != nil {
		return "", err
	}
	// boxd takes no allow-list together with an image, so the image itself can
	// reach the internet until this returns. Nothing of the Session is in the
	// machine before the worker connects to it.
	_, err = p.api.SetVmEgressAllow(ctx, &boxdapi.SetVmEgressAllowRequest{Vm: created.GetVmId(), Entries: blocked})
	if err != nil {
		return "", fmt.Errorf("block outbound traffic: %w", err)
	}
	return created.GetVmId(), nil
}

// parseSnapshot reads "name" or "name@version".
func parseSnapshot(s string) (name string, version *uint64, err error) {
	name, number, pinned := strings.Cut(s, "@")
	if pinned {
		v, err := strconv.ParseUint(number, 10, 64)
		if err != nil || v == 0 {
			return "", nil, fmt.Errorf("base: %q is not a snapshot version", number)
		}
		version = &v
	}
	if name == "" {
		return "", nil, errors.New("base: the snapshot has no name")
	}
	return name, version, nil
}

// size is the smallest machine with the resources the profile asks for. Zeroes
// leave the choice to boxd.
func size(profile workerapi.WorkerProfile) (vcpu uint32, memoryMiB int32, err error) {
	if profile.CPUMillis == 0 && profile.MemoryMiB == 0 {
		return 0, 0, nil
	}
	for _, s := range sizes {
		if int64(s.vcpu)*1000 >= int64(profile.CPUMillis) && s.memoryMiB >= profile.MemoryMiB {
			return s.vcpu, s.memoryMiB, nil
		}
	}
	return 0, 0, fmt.Errorf("resources: boxd has no machine with %dm CPU and %d MiB of memory", profile.CPUMillis, profile.MemoryMiB)
}

func (p *Provider) waitRunning(ctx context.Context, id string) (*boxdapi.GetVmResponse, error) {
	for {
		vm, err := p.api.GetVm(ctx, &boxdapi.GetVmRequest{VmId: id})
		if err != nil && status.Code(err) != codes.Unavailable {
			return nil, err
		}
		switch vm.GetStatus() {
		case "running":
			return vm, nil
		case "failed", "stopped", "destroyed":
			return nil, fmt.Errorf("the machine is %s: %s", vm.GetStatus(), cmp.Or(vm.GetFailureReason(), "boxd gave no reason"))
		}
		if err := p.wait(ctx); err != nil {
			return nil, err
		}
	}
}

// check refuses a machine that is not closed off as asked, or is smaller than
// the profile asks for. A snapshot can cause both: boxd adds the hosts its
// machine was allowed to ours, and it sets the size.
func check(vm *boxdapi.GetVmResponse, profile workerapi.WorkerProfile) error {
	if !slices.Equal(vm.GetEgressAllow(), blocked) {
		return fmt.Errorf("outbound traffic is not blocked: the allow-list is %q", vm.GetEgressAllow())
	}
	if !vm.GetIsolated() || !vm.GetSshDisabled() {
		return errors.New("the machine is not isolated, or boxd's own SSH is on")
	}
	if int64(vm.GetVcpu())*1000 < int64(profile.CPUMillis) ||
		vm.GetMemoryBytes() < uint64(profile.MemoryMiB)*mib ||
		vm.GetDiskBytes() < uint64(profile.DiskGiB)*gib {
		return fmt.Errorf("the machine is smaller than the Sandbox Profile asks for: %d vCPU, %d MiB of memory, %d GiB of disk",
			vm.GetVcpu(), vm.GetMemoryBytes()/mib, vm.GetDiskBytes()/gib)
	}
	return nil
}

// startSSH returns the host key, which comes over boxd's API and never from
// the SSH connection it later proves.
func (p *Provider) startSSH(ctx context.Context, id string, key ssh.PublicKey) (ssh.PublicKey, error) {
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	command := fmt.Sprintf("sh -c %s sshd %s %d", quote(startSSH), quote(authorized), sshPort)
	for {
		out, err := p.exec(ctx, id, command)
		if status.Code(err) == codes.Unavailable {
			// A machine can be running a moment before it takes commands. The
			// script may run twice.
			if waitErr := p.wait(ctx); waitErr != nil {
				return nil, errors.Join(waitErr, err)
			}
			continue
		}
		if err != nil {
			return nil, err
		}
		hostKey, _, _, _, err := ssh.ParseAuthorizedKey([]byte(out))
		if err != nil {
			return nil, fmt.Errorf("read the host key: %w", err)
		}
		// In a machine whose image starts nothing that keeps running, boxd ends
		// the server together with the command that started it.
		if _, err := p.exec(ctx, id, sshRunning); err != nil {
			return nil, fmt.Errorf("the server stopped with the command that started it; the base must start an init, such as systemd: %w", err)
		}
		return hostKey, nil
	}
}

func (p *Provider) wait(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(p.poll):
		return nil
	}
}

// List returns the machines that carry Ivaldi's label.
func (p *Provider) List(ctx context.Context) ([]sandbox.Instance, error) {
	return p.list(ctx, sessionLabel)
}

func (p *Provider) list(ctx context.Context, selector string) ([]sandbox.Instance, error) {
	result, err := p.api.ListVms(ctx, &boxdapi.ListVmsRequest{Org: p.org, LabelSelector: []string{selector}})
	if err != nil {
		return nil, fmt.Errorf("boxd: list machines: %w", err)
	}
	var instances []sandbox.Instance
	for _, vm := range result.GetVms() {
		// The caller deletes what it finds here, so do not rely on the filter.
		if session := vm.GetLabels()[sessionLabel]; session != "" {
			instances = append(instances, sandbox.Instance{ID: vm.GetVmId(), SessionID: session})
		}
	}
	return instances, nil
}

// Delete removes a machine that Ivaldi made. One that is gone is no error.
func (p *Provider) Delete(ctx context.Context, id string) error {
	vm, err := p.api.GetVm(ctx, &boxdapi.GetVmRequest{VmId: id})
	if status.Code(err) == codes.NotFound {
		return nil
	}
	if err != nil {
		return fmt.Errorf("boxd: read machine %s: %w", id, err)
	}
	if vm.GetLabels()[sessionLabel] == "" {
		return fmt.Errorf("boxd: machine %s is not Ivaldi's", id)
	}
	_, err = p.api.DestroyVm(ctx, &boxdapi.DestroyVmRequest{VmId: id})
	if err != nil && status.Code(err) != codes.NotFound {
		return fmt.Errorf("boxd: delete machine %s: %w", id, err)
	}
	return nil
}

func (p *Provider) deleteSession(ctx context.Context, session string) error {
	instances, err := p.list(ctx, sessionLabel+"="+session)
	if err != nil {
		return err
	}
	for _, instance := range instances {
		if instance.SessionID == session {
			err = errors.Join(err, p.Delete(ctx, instance.ID))
		}
	}
	return err
}
