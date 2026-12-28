package boxd

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/boxd/boxdapi"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// fakeBoxd serves the API from memory. It holds one machine that Ivaldi did
// not make, and answers calls in turn, so it needs no lock.
type fakeBoxd struct {
	boxdapi.UnimplementedBoxdApiServer

	machines map[string]*boxdapi.GetVmResponse
	key      string // the API key it last saw

	image    *boxdapi.CreateVmRequest
	snapshot *boxdapi.CreateVmFromSnapshotRequest
	// allowed is what a snapshot's machine was allowed to reach.
	allowed []string
	// createErr is returned after the machine was made.
	createErr error
	// notReady is how many commands are refused first.
	notReady int
	exec     func(command string) (stdout, stderr string, exit int32)
	port     *boxdapi.ExposePortResponse
}

const machineID = "vm-1"

func newKey(t *testing.T) ssh.PublicKey {
	t.Helper()
	public, _, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	key, err := ssh.NewPublicKey(public)
	require.NoError(t, err)
	return key
}

// start serves the fake and returns a Provider that calls it.
func (f *fakeBoxd) start(t *testing.T) *Provider {
	t.Helper()
	if f.machines == nil {
		f.machines = map[string]*boxdapi.GetVmResponse{"vm-other": {VmId: "vm-other", Status: "running"}}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	server := grpc.NewServer()
	boxdapi.RegisterBoxdApiServer(server, f)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(server.Stop)
	provider, err := New(Config{
		APIURL: "http://" + listener.Addr().String(),
		Org:    "acme",
		Key:    func() (string, error) { return "bxd_test", nil },
	})
	require.NoError(t, err)
	provider.poll = time.Millisecond
	t.Cleanup(func() { _ = provider.Close() })
	return provider
}

func (f *fakeBoxd) add(labels map[string]string, isolated bool, egress []string, config *boxdapi.VmConfig) (*boxdapi.CreateVmResponse, error) {
	if size := config.GetDiskBytes(); size != 0 && size != 100*gib {
		return nil, status.Error(codes.InvalidArgument, "per-machine disk sizing is refused")
	}
	f.machines[machineID] = &boxdapi.GetVmResponse{
		VmId:        machineID,
		Status:      "starting",
		Labels:      labels,
		Isolated:    isolated,
		EgressAllow: egress,
		SshDisabled: !config.GetNetwork().GetSsh(),
		Vcpu:        max(config.GetVcpu(), 2),
		MemoryBytes: max(config.GetMemoryBytes(), 8*gib),
		DiskBytes:   100 * gib,
	}
	return &boxdapi.CreateVmResponse{VmId: machineID}, f.createErr
}

func (f *fakeBoxd) CreateVm(ctx context.Context, r *boxdapi.CreateVmRequest) (*boxdapi.CreateVmResponse, error) {
	if md, ok := metadata.FromIncomingContext(ctx); ok {
		f.key = strings.Join(md.Get("authorization"), ",")
	}
	f.image = r
	return f.add(r.GetLabels(), r.GetIsolated(), nil, r.GetConfig())
}

func (f *fakeBoxd) CreateVmFromSnapshot(_ context.Context, r *boxdapi.CreateVmFromSnapshotRequest) (*boxdapi.CreateVmResponse, error) {
	f.snapshot = r
	egress := r.GetSpec().GetEgress()
	if len(f.allowed) > 0 {
		egress = f.allowed // "none" is dropped beside other hosts
	}
	return f.add(r.GetSpec().GetLabels(), r.GetSpec().GetIsolated(), egress, r.GetConfig())
}

func (f *fakeBoxd) SetVmEgressAllow(_ context.Context, r *boxdapi.SetVmEgressAllowRequest) (*boxdapi.SetVmEgressAllowResponse, error) {
	f.machines[r.GetVm()].EgressAllow = r.GetEntries()
	return &boxdapi.SetVmEgressAllowResponse{Entries: r.GetEntries()}, nil
}

func (f *fakeBoxd) SetAutoHibernateTimeout(context.Context, *boxdapi.SetAutoHibernateTimeoutRequest) (*boxdapi.SetAutoHibernateTimeoutResponse, error) {
	return &boxdapi.SetAutoHibernateTimeoutResponse{}, nil
}

// GetVm answers with the current state and then starts the machine.
func (f *fakeBoxd) GetVm(_ context.Context, r *boxdapi.GetVmRequest) (*boxdapi.GetVmResponse, error) {
	vm, ok := f.machines[r.GetVmId()]
	if !ok {
		return nil, status.Error(codes.NotFound, "no such machine")
	}
	answer := &boxdapi.GetVmResponse{
		VmId: vm.VmId, Status: vm.Status, Labels: vm.Labels, Isolated: vm.Isolated, EgressAllow: vm.EgressAllow,
		SshDisabled: vm.SshDisabled, Vcpu: vm.Vcpu, MemoryBytes: vm.MemoryBytes, DiskBytes: vm.DiskBytes,
	}
	vm.Status = "running"
	return answer, nil
}

// ListVms ignores the selector, as boxd did before it had labels.
func (f *fakeBoxd) ListVms(context.Context, *boxdapi.ListVmsRequest) (*boxdapi.ListVmsResponse, error) {
	result := &boxdapi.ListVmsResponse{}
	for _, vm := range f.machines {
		result.Vms = append(result.Vms, vm)
	}
	return result, nil
}

func (f *fakeBoxd) DestroyVm(_ context.Context, r *boxdapi.DestroyVmRequest) (*boxdapi.DestroyVmResponse, error) {
	delete(f.machines, r.GetVmId())
	return &boxdapi.DestroyVmResponse{}, nil
}

func (f *fakeBoxd) Exec(stream grpc.BidiStreamingServer[boxdapi.ExecChunk, boxdapi.ExecChunk]) error {
	first, err := stream.Recv()
	if err != nil {
		return err
	}
	if f.notReady > 0 {
		f.notReady--
		return status.Error(codes.Unavailable, "the machine's agent did not answer")
	}
	stdout, stderr, exit := f.exec(first.GetCommand())
	return errors.Join(
		stream.Send(&boxdapi.ExecChunk{Data: []byte(stderr), IsStderr: true}),
		stream.Send(&boxdapi.ExecChunk{Data: []byte(stdout)}),
		stream.Send(&boxdapi.ExecChunk{ExitCode: exit}),
	)
}

func (f *fakeBoxd) ExposePort(_ context.Context, r *boxdapi.ExposePortRequest) (*boxdapi.ExposePortResponse, error) {
	if r.GetVm() != machineID || r.GetVmPort() != sshPort || r.GetProtocol() != "tcp" {
		return nil, status.Error(codes.InvalidArgument, "unexpected forward")
	}
	return f.port, nil
}

func TestCreateFromImage(t *testing.T) {
	hostKey, sessionKey := newKey(t), newKey(t)
	var command string
	fake := &fakeBoxd{
		notReady: 2,
		port:     &boxdapi.ExposePortResponse{Dns: "vm.boxd.test", PublicPort: 30022},
		exec: func(c string) (string, string, int32) {
			if c != sshRunning {
				command = c
			}
			return string(ssh.MarshalAuthorizedKey(hostKey)), "", 0
		},
	}
	provider := fake.start(t)

	endpoint, err := provider.Create(t.Context(), sandbox.Spec{
		SessionID: "ses_01ABC",
		Profile: workerapi.WorkerProfile{
			Base: "ghcr.io/acme/sandbox@sha256:abc", MaxDuration: "1h", CPUMillis: 1500, MemoryMiB: 12000, DiskGiB: 20,
		},
		Waiting: 24 * time.Hour,
	}, sessionKey)
	require.NoError(t, err)

	require.Equal(t, sandbox.Instance{ID: machineID, SessionID: "ses_01ABC"}, endpoint.Instance)
	require.Equal(t, "vm.boxd.test:30022", endpoint.Address)
	require.Equal(t, "sandbox", endpoint.User)
	require.Equal(t, hostKey.Marshal(), endpoint.HostKey.Marshal())
	require.Contains(t, command, strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sessionKey))))

	require.Equal(t, "Bearer bxd_test", fake.key)
	require.Equal(t, "ivaldi-ses-01abc", fake.image.GetName())
	require.Equal(t, "ghcr.io/acme/sandbox@sha256:abc", fake.image.GetImageRef())
	require.Equal(t, "acme", fake.image.GetOrg())
	require.Equal(t, uint64(24*60*60+90*60), fake.image.GetDeleteAfterSecs())
	require.Equal(t, uint32(4), fake.image.GetConfig().GetVcpu())
	require.Equal(t, uint64(16*gib), fake.image.GetConfig().GetMemoryBytes())
	// Zero turns suspension off. Unset would leave boxd's default on.
	require.NotNil(t, fake.image.GetConfig().GetSrf().AutoSuspendTimeoutSecs)
	require.Zero(t, *fake.image.GetConfig().GetSrf().AutoSuspendTimeoutSecs)
	require.Equal(t, []string{"none"}, fake.machines[machineID].GetEgressAllow())
}

func TestCreateFromSnapshot(t *testing.T) {
	hostKey := newKey(t)
	fake := &fakeBoxd{
		port: &boxdapi.ExposePortResponse{Dns: "vm.boxd.test", PublicPort: 30022},
		exec: func(string) (string, string, int32) { return string(ssh.MarshalAuthorizedKey(hostKey)), "", 0 },
	}
	provider := fake.start(t)

	_, err := provider.Create(t.Context(), sandbox.Spec{
		SessionID: "ses_1",
		Profile:   workerapi.WorkerProfile{Base: "snapshot:golden@4"},
	}, newKey(t))
	require.NoError(t, err)
	require.Equal(t, "golden", fake.snapshot.GetSnapshot())
	require.Equal(t, uint64(4), fake.snapshot.GetVersion())
	require.Equal(t, []string{"none"}, fake.snapshot.GetSpec().GetEgress())
	require.True(t, fake.snapshot.GetSpec().GetIsolated())
}

// Whatever goes wrong, the machine that was made is deleted, and only that one.
func TestCreateCleansUp(t *testing.T) {
	works := func(string) (string, string, int32) { return "ssh-ed25519 AAAA", "", 0 }
	hostKey := string(ssh.MarshalAuthorizedKey(newKey(t)))
	stops := func(command string) (string, string, int32) {
		if command == sshRunning {
			return "", "", 1
		}
		return hostKey, "", 0
	}
	tests := map[string]struct {
		fake    *fakeBoxd
		profile workerapi.WorkerProfile
		want    string
	}{
		"the create call fails after making it": {
			&fakeBoxd{createErr: status.Error(codes.DeadlineExceeded, "too slow"), exec: works}, workerapi.WorkerProfile{Base: "image"}, "too slow",
		},
		"the snapshot allows hosts": {
			&fakeBoxd{allowed: []string{"github.com"}, exec: works}, workerapi.WorkerProfile{Base: "snapshot:golden"}, "not blocked",
		},
		"the snapshot is too small": {
			&fakeBoxd{exec: works}, workerapi.WorkerProfile{Base: "snapshot:golden", MemoryMiB: 16384}, "smaller",
		},
		"the disk is too small": {
			&fakeBoxd{exec: works}, workerapi.WorkerProfile{Base: "image", DiskGiB: 200}, "smaller",
		},
		"sshd does not start": {
			&fakeBoxd{exec: func(string) (string, string, int32) { return "", "no sshd here", 1 }}, workerapi.WorkerProfile{Base: "image"}, "no sshd here",
		},
		"sshd stops with its command": {
			&fakeBoxd{exec: stops}, workerapi.WorkerProfile{Base: "image"}, "must start an init",
		},
		"the host key is unreadable": {
			&fakeBoxd{exec: works}, workerapi.WorkerProfile{Base: "image"}, "host key",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			provider := test.fake.start(t)
			_, err := provider.Create(t.Context(), sandbox.Spec{SessionID: "ses_1", Profile: test.profile}, newKey(t))
			require.ErrorContains(t, err, test.want)
			require.NotContains(t, test.fake.machines, machineID)
			require.Contains(t, test.fake.machines, "vm-other")
		})
	}
}

func TestCreateWithRefusedKey(t *testing.T) {
	for code, refused := range map[codes.Code]bool{codes.Unauthenticated: true, codes.PermissionDenied: true, codes.InvalidArgument: false} {
		fake := &fakeBoxd{createErr: status.Error(code, "no")}
		provider := fake.start(t)
		_, err := provider.Create(t.Context(), sandbox.Spec{SessionID: "ses_01ABC", Profile: workerapi.WorkerProfile{Base: "image"}}, newKey(t))
		require.Error(t, err)
		require.Equal(t, refused, errors.Is(err, sandbox.ErrKeyRefused), code)
	}
}

func TestCreateRefusesProfile(t *testing.T) {
	tests := map[string]workerapi.WorkerProfile{
		"no machine with":        {Base: "image", CPUMillis: 9000},
		"not a snapshot version": {Base: "snapshot:golden@latest"},
		"no name":                {Base: "snapshot:"},
		"max_duration":           {Base: "image", MaxDuration: "soon"},
	}
	for want, profile := range tests {
		t.Run(want, func(t *testing.T) {
			fake := &fakeBoxd{}
			_, err := fake.start(t).Create(t.Context(), sandbox.Spec{SessionID: "ses_1", Profile: profile}, newKey(t))
			require.ErrorContains(t, err, want)
			require.Nil(t, fake.image)
			require.Nil(t, fake.snapshot)
		})
	}
}

func TestOnlyIvaldisMachines(t *testing.T) {
	fake := &fakeBoxd{machines: map[string]*boxdapi.GetVmResponse{
		machineID:  {VmId: machineID, Labels: map[string]string{sessionLabel: "ses_1"}},
		"vm-other": {VmId: "vm-other"},
	}}
	provider := fake.start(t)

	instances, err := provider.List(t.Context())
	require.NoError(t, err)
	require.Equal(t, []sandbox.Instance{{ID: machineID, SessionID: "ses_1"}}, instances)

	require.ErrorContains(t, provider.Delete(t.Context(), "vm-other"), "not Ivaldi's")
	require.NoError(t, provider.Delete(t.Context(), machineID))
	require.NoError(t, provider.Delete(t.Context(), machineID), "deleting it again is no error")
	require.Contains(t, fake.machines, "vm-other")
	require.NotContains(t, fake.machines, machineID)
}
