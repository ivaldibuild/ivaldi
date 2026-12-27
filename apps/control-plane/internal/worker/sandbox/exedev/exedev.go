// Package exedev runs each Session's sandbox as a VM on exe.dev.
//
// A VM reaches exe.dev's own services and not the internet. The worker
// connects through exe.dev's SSH proxy, with a key that opens that VM only.
package exedev

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	// Tag marks a VM as Ivaldi's. An operator limits the worker's token to it.
	Tag = "ivaldi"
	// namePrefix begins the names of Ivaldi's VMs and of their SSH keys.
	namePrefix = "ivaldi-"
	// sessionComment precedes the Session's ID in the VM's comment.
	sessionComment = "Ivaldi Session "

	sshAddress = "vm.exe.xyz:22"

	// createTimeout covers the nine minutes that exe.dev allows for a new VM.
	createTimeout  = 10 * time.Minute
	cleanupTimeout = 30 * time.Second

	blocked  = "integrations"
	noEmails = "none"
	// reflection tells a VM about itself, and accepts nothing.
	reflection = "reflection"
	// listAttached asks reflection, from inside a VM, what is attached to it.
	listAttached = "curl -fsS --noproxy '*' -m 10 https://reflection.int.exe.xyz/integrations"
)

// hostKeys are the fingerprints of exe.dev's SSH proxy, from
// https://exe.dev/docs/faq/host-key.
var hostKeys = []string{
	"SHA256:JJOP/lwiBGOMilfONPWZCXUrfK154cnJFXcqlsi6lPo",
	"SHA256:hKl7ytOK/C1HkneM+C3Y7F571sKpuXdNvvQ+C1WDi6I",
	"SHA256:VRQ6d0I/c3AIS76uGdwqFmecyNa3k6vRGZhrl5tf17E",
}

// sessionID is what can be part of a VM's name.
var sessionID = regexp.MustCompile(`^[A-Za-z0-9]+([_-][A-Za-z0-9]+)*$`)

// Config is how to reach exe.dev.
type Config struct {
	// APIURL defaults to DefaultAPIURL.
	APIURL string
	// Token returns the API token. It is called for every request.
	Token func() (string, error)
	// Refused, unless nil, is called when exe.dev refuses the token.
	Refused func()
}

// Provider creates and deletes exe.dev VMs. A VM's ID is its name.
type Provider struct {
	api *client
	// ssh and hostKeys are the SSH proxy's address and accepted fingerprints.
	ssh      string
	hostKeys []string
}

var _ sandbox.Provider = (*Provider)(nil)

// New returns a Provider without calling exe.dev.
func New(cfg Config) (*Provider, error) {
	if cfg.Token == nil {
		return nil, errors.New("exe.dev: an API token is required")
	}
	api, err := newClient(cmp.Or(cfg.APIURL, DefaultAPIURL), cfg.Token)
	if err != nil {
		return nil, err
	}
	api.refused = cfg.Refused
	return &Provider{api: api, ssh: sshAddress, hostKeys: hostKeys}, nil
}

// Outbound is open until exe.dev's control socket in each VM is known to be no
// way out (docs/design/sessions.md).
func (p *Provider) Outbound() string { return workerapi.OutboundOpen }

// vm is a VM as exe.dev's new and ls commands describe it.
type vm struct {
	Name    string   `json:"vm_name"`
	Tags    []string `json:"tags"`
	Comment string   `json:"comment"`
	Egress  string   `json:"egress_policy"`
	// Error is set when a VM was made but a later step of new failed.
	Error string `json:"error"`
}

func (v vm) session() string {
	session, ok := strings.CutPrefix(v.Comment, sessionComment)
	if !ok || !slices.Contains(v.Tags, Tag) {
		return ""
	}
	return session
}

// Create starts a VM that accepts key, and deletes it again if any step fails.
func (p *Provider) Create(ctx context.Context, spec sandbox.Spec, key ssh.PublicKey) (sandbox.Endpoint, error) {
	if !sessionID.MatchString(spec.SessionID) || key == nil {
		return sandbox.Endpoint{}, errors.New("exe.dev: a Session and its public key are required")
	}
	ctx, cancel := context.WithTimeout(ctx, createTimeout)
	defer cancel()
	// Names are unique across exe.dev, so one Session never gets two VMs.
	name := namePrefix + strings.ReplaceAll(strings.ToLower(spec.SessionID), "_", "-")
	hostKey, err := p.create(ctx, name, spec, key)
	if err != nil {
		// A create that timed out may still have made the VM.
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
		defer stop()
		return sandbox.Endpoint{}, errors.Join(fmt.Errorf("exe.dev: %w", err), p.Delete(cleanup, name))
	}
	return sandbox.Endpoint{
		Instance: sandbox.Instance{ID: name, SessionID: spec.SessionID},
		Address:  p.ssh,
		User:     "vm+" + name,
		HostKey:  hostKey,
	}, nil
}

func (p *Provider) create(ctx context.Context, name string, spec sandbox.Spec, key ssh.PublicKey) (ssh.PublicKey, error) {
	var created vm
	if err := p.api.run(ctx, &created, newCommand(name, spec)...); err != nil {
		return nil, fmt.Errorf("create VM: %w", err)
	}
	if created.Error != "" {
		return nil, fmt.Errorf("create VM: %s", created.Error)
	}
	if created.Name != name || created.Egress != blocked {
		return nil, fmt.Errorf("create VM: got %q with the egress policy %q", created.Name, created.Egress)
	}
	// A VM can send emails until this is set, which takes an existing VM.
	// Nothing of the Session is in it before the worker connects.
	if err := p.stopEmails(ctx, name); err != nil {
		return nil, fmt.Errorf("turn off email: %w", err)
	}
	if err := p.checkIntegrations(ctx, name); err != nil {
		return nil, fmt.Errorf("check integrations: %w", err)
	}
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	// exe.dev names a key after its comment.
	if err := p.api.run(ctx, nil, "ssh-key", "add", "--vm="+name, authorized+" "+name); err != nil {
		return nil, fmt.Errorf("add SSH key: %w", err)
	}
	hostKey, err := p.hostKey(ctx)
	if err != nil {
		return nil, fmt.Errorf("check the SSH host key: %w", err)
	}
	return hostKey, nil
}

func newCommand(name string, spec sandbox.Spec) []string {
	command := []string{
		"new",
		"--name=" + name,
		"--image=" + spec.Profile.Base,
		"--egress=" + blocked,
		"--tag=" + Tag,
		"--comment=" + sessionComment + spec.SessionID,
		"--no-email",
	}
	size := func(flag string, amount, per int32, unit string) {
		if amount > 0 {
			command = append(command, flag+strconv.Itoa(int((amount+per-1)/per))+unit)
		}
	}
	size("--cpu=", spec.Profile.CPUMillis, 1000, "")
	size("--memory=", spec.Profile.MemoryMiB, 1024, "GB")
	size("--disk=", spec.Profile.DiskGiB, 1, "GB")
	return command
}

func (p *Provider) stopEmails(ctx context.Context, name string) error {
	if err := p.api.run(ctx, nil, "share", "receive-email", name, "--reply-policy="+noEmails); err != nil {
		return err
	}
	var email struct {
		Enabled bool   `json:"email_enabled"`
		Policy  string `json:"reply_policy"`
	}
	if err := p.api.run(ctx, &email, "share", "receive-email", name); err != nil {
		return err
	}
	if email.Enabled || email.Policy != noEmails {
		return fmt.Errorf("the reply policy is %q, and receiving email is on: %t", email.Policy, email.Enabled)
	}
	return nil
}

// checkIntegrations refuses a VM with an integration that leads out of it.
// Every integration that the account attaches to all VMs is in reach of a
// blocked one, without a credential.
func (p *Provider) checkIntegrations(ctx context.Context, name string) error {
	out, err := p.api.inVM(ctx, name, listAttached)
	if err != nil {
		return err
	}
	var attached struct {
		Integrations []struct{ Name, Type string } `json:"integrations"`
	}
	if err := json.Unmarshal([]byte(out), &attached); err != nil {
		return fmt.Errorf("read the VM's integrations: %w", err)
	}
	if attached.Integrations == nil {
		return errors.New("read the VM's integrations: the answer has no list")
	}
	var names []string
	for _, integration := range attached.Integrations {
		if integration.Type != reflection {
			names = append(names, integration.Name)
		}
	}
	if len(names) > 0 {
		return fmt.Errorf("detach these integrations from Ivaldi's VMs in exe.dev: %s", strings.Join(names, ", "))
	}
	return nil
}

// hostKey returns the SSH proxy's key once its fingerprint is a published one.
func (p *Provider) hostKey(ctx context.Context) (ssh.PublicKey, error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", p.ssh)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	defer context.AfterFunc(ctx, func() { _ = conn.Close() })()
	var found ssh.PublicKey
	seen := errors.New("host key seen")
	_, _, _, err = ssh.NewClientConn(conn, p.ssh, &ssh.ClientConfig{
		// The proxy also offers certificates, whose fingerprints are not published.
		HostKeyAlgorithms: []string{ssh.KeyAlgoED25519, ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256},
		HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			found = key
			return seen
		},
	})
	if found == nil {
		return nil, err
	}
	if fingerprint := ssh.FingerprintSHA256(found); !slices.Contains(p.hostKeys, fingerprint) {
		return nil, fmt.Errorf("%w: %s is not one that exe.dev publishes", sandbox.ErrHostKey, fingerprint)
	}
	return found, nil
}

// List returns the VMs that carry Ivaldi's tag and a Session.
func (p *Provider) List(ctx context.Context) ([]sandbox.Instance, error) {
	vms, err := p.list(ctx)
	if err != nil {
		return nil, err
	}
	var instances []sandbox.Instance
	for _, v := range vms {
		if session := v.session(); session != "" {
			instances = append(instances, sandbox.Instance{ID: v.Name, SessionID: session})
		}
	}
	return instances, nil
}

func (p *Provider) list(ctx context.Context) ([]vm, error) {
	var answer struct {
		VMs []vm `json:"vms"`
	}
	if err := p.api.run(ctx, &answer, "ls"); err != nil {
		return nil, fmt.Errorf("exe.dev: list VMs: %w", err)
	}
	return answer.VMs, nil
}

// Delete removes a VM that Ivaldi made, and its SSH key, which would outlive
// it. One that is gone is no error.
func (p *Provider) Delete(ctx context.Context, name string) error {
	vms, err := p.list(ctx)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(vms, func(v vm) bool { return v.Name == name })
	if !strings.HasPrefix(name, namePrefix) || i >= 0 && vms[i].session() == "" {
		return fmt.Errorf("exe.dev: VM %s is not Ivaldi's", name)
	}
	err = p.deleteKey(ctx, name)
	if i >= 0 {
		err = errors.Join(err, p.deleteVM(ctx, name))
	}
	return err
}

func (p *Provider) deleteVM(ctx context.Context, name string) error {
	var answer struct {
		Deleted  []string          `json:"deleted"`
		NotFound []string          `json:"not_found"`
		Errors   map[string]string `json:"errors"`
	}
	if err := p.api.run(ctx, &answer, "rm", name); err != nil {
		return fmt.Errorf("exe.dev: delete VM %s: %w", name, err)
	}
	if !slices.Contains(answer.Deleted, name) && !slices.Contains(answer.NotFound, name) {
		return fmt.Errorf("exe.dev: delete VM %s: %s", name, cmp.Or(answer.Errors[name], "no reason given"))
	}
	return nil
}

func (p *Provider) deleteKey(ctx context.Context, name string) error {
	var answer struct {
		Keys []struct {
			Name      string `json:"name"`
			PublicKey string `json:"public_key"`
		} `json:"ssh_keys"`
	}
	if err := p.api.run(ctx, &answer, "ssh-key", "list"); err != nil {
		return fmt.Errorf("exe.dev: list SSH keys: %w", err)
	}
	for _, key := range answer.Keys {
		if key.Name != name {
			continue
		}
		if err := p.api.run(ctx, nil, "ssh-key", "remove", key.PublicKey); err != nil {
			return fmt.Errorf("exe.dev: delete the SSH key of VM %s: %w", name, err)
		}
	}
	return nil
}
