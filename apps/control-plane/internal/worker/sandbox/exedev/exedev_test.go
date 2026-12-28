package exedev

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

const (
	vmName      = "ivaldi-ses-01abc"
	attachedOne = `{"integrations":[{"name":"reflection","type":"reflection"}]}`
	attachedTwo = `{"integrations":[{"name":"reflection","type":"reflection"},{"name":"models","type":"llm"}]}`
)

type answer struct {
	status int
	body   string
}

// fakeExe answers commands in turn, so it needs no lock. It holds one VM and
// one SSH key that Ivaldi did not make.
type fakeExe struct {
	vms      map[string]vm
	keys     map[string]string // public keys by name
	policy   string
	attached string
	commands []string
	auth     string
	// instead holds answers to give, once each, to commands with this prefix.
	instead map[string]answer
}

func newFake() *fakeExe {
	return &fakeExe{
		vms:      map[string]vm{"mine": {Name: "mine", Egress: "all"}},
		keys:     map[string]string{"laptop": "ssh-ed25519 BBBB"},
		policy:   "all",
		attached: attachedOne,
		instead:  map[string]answer{},
	}
}

func (f *fakeExe) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	line := string(raw)
	f.commands = append(f.commands, line)
	f.auth = r.Header.Get("Authorization")
	reply := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	for prefix, a := range f.instead {
		if strings.HasPrefix(line, prefix) {
			delete(f.instead, prefix)
			if prefix == "new" {
				f.vms[vmName] = vm{Name: vmName, Tags: []string{Tag}, Comment: sessionComment + "ses_01ABC"}
			}
			w.WriteHeader(a.status)
			_, _ = io.WriteString(w, a.body)
			return
		}
	}
	words := strings.Fields(line)
	switch {
	case words[0] == "new":
		f.vms[vmName] = vm{Name: vmName, Tags: []string{Tag}, Comment: sessionComment + "ses_01ABC", Egress: "integrations"}
		reply(f.vms[vmName])
	case strings.HasPrefix(line, "share receive-email"):
		if policy, ok := strings.CutPrefix(words[len(words)-1], "--reply-policy="); ok {
			f.policy = policy
		}
		reply(map[string]any{"vm_name": words[2], "email_enabled": false, "reply_policy": f.policy})
	case words[0] == "ssh":
		w.Header().Set("Trailer", exitTrailer)
		_, _ = io.WriteString(w, f.attached)
		w.Header().Set(exitTrailer, "0")
	case strings.HasPrefix(line, "ssh-key add"):
		key, _ := strings.CutSuffix(line[strings.Index(line, "'")+1:], "'")
		parts := strings.Fields(key)
		f.keys[parts[2]] = parts[0] + " " + parts[1]
		reply(map[string]string{"status": "added"})
	case line == "ssh-key list":
		keys := []map[string]string{}
		for name, key := range f.keys {
			keys = append(keys, map[string]string{"name": name, "public_key": key})
		}
		reply(map[string]any{"ssh_keys": keys})
	case strings.HasPrefix(line, "ssh-key remove"):
		for name, key := range f.keys {
			if strings.Contains(line, key) {
				delete(f.keys, name)
			}
		}
		reply(map[string]string{"status": "removed"})
	case line == "ls":
		vms := []vm{}
		for _, v := range f.vms {
			vms = append(vms, v)
		}
		reply(map[string]any{"vms": vms})
	case words[0] == "rm":
		delete(f.vms, words[1])
		reply(map[string]any{"deleted": words[1:], "failed": []string{}})
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// start serves the fake and an SSH server, and returns a Provider that calls
// them and the server's host key.
func (f *fakeExe) start(t *testing.T) (*Provider, ssh.PublicKey) {
	t.Helper()
	server := httptest.NewServer(f)
	t.Cleanup(server.Close)
	provider, err := New(Config{APIURL: server.URL, Token: func() (string, error) { return "exe1.test", nil }})
	require.NoError(t, err)
	provider.api.retry = time.Millisecond

	signer := newSigner(t)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	config := &ssh.ServerConfig{NoClientAuth: true}
	config.AddHostKey(certificate(t, signer))
	config.AddHostKey(signer)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() { _, _, _, _ = ssh.NewServerConn(conn, config) }()
		}
	}()
	provider.ssh = listener.Addr().String()
	provider.hostKeys = []string{ssh.FingerprintSHA256(signer.PublicKey())}
	return provider, signer.PublicKey()
}

func newSigner(t *testing.T) ssh.Signer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(nil)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(private)
	require.NoError(t, err)
	return signer
}

// certificate is one that a server can offer besides its plain host key.
func certificate(t *testing.T, key ssh.Signer) ssh.Signer {
	t.Helper()
	cert := &ssh.Certificate{Key: key.PublicKey(), CertType: ssh.HostCert, ValidBefore: ssh.CertTimeInfinity}
	require.NoError(t, cert.SignCert(rand.Reader, key))
	signer, err := ssh.NewCertSigner(cert, key)
	require.NoError(t, err)
	return signer
}

func TestCreate(t *testing.T) {
	fake := newFake()
	fake.instead["new --name"] = answer{http.StatusTooManyRequests, `{"error":"slow down"}`}
	fake.instead["ssh ivaldi"] = answer{http.StatusUnprocessableEntity, `{"code":"vm_unreachable","error":"starting"}`}
	provider, hostKey := fake.start(t)
	key := newSigner(t).PublicKey()

	endpoint, err := provider.Create(t.Context(), sandbox.Spec{
		SessionID: "ses_01ABC",
		Profile: workerapi.WorkerProfile{
			Base: "ghcr.io/acme/sandbox@sha256:abc", CPUMillis: 1500, MemoryMiB: 4096, DiskGiB: 20,
		},
	}, key)
	require.NoError(t, err)

	require.Equal(t, sandbox.Instance{ID: vmName, SessionID: "ses_01ABC"}, endpoint.Instance)
	require.Equal(t, "vm+"+vmName, endpoint.User)
	require.Equal(t, provider.ssh, endpoint.Address)
	require.Equal(t, hostKey.Marshal(), endpoint.HostKey.Marshal())

	require.Equal(t, "Bearer exe1.test", fake.auth)
	require.Equal(t, "new --name="+vmName+" --image=ghcr.io/acme/sandbox@sha256:abc --egress=integrations --tag=ivaldi"+
		" '--comment=Ivaldi Session ses_01ABC' --no-email --cpu=2 --memory=4GB --disk=20GB", fake.commands[1])
	require.Equal(t, "none", fake.policy)
	// The key opens this VM only, and only once the VM is closed off.
	authorized := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))
	require.Equal(t, "ssh-key add --vm="+vmName+" '"+authorized+" "+vmName+"'", fake.commands[len(fake.commands)-1])

	instances, err := provider.List(t.Context())
	require.NoError(t, err)
	require.Equal(t, []sandbox.Instance{endpoint.Instance}, instances)

	require.NoError(t, provider.Delete(t.Context(), vmName))
	require.NoError(t, provider.Delete(t.Context(), vmName), "deleting it again is no error")
	require.ErrorContains(t, provider.Delete(t.Context(), "mine"), "not Ivaldi's")
	require.Equal(t, []string{"mine"}, keysOf(fake.vms))
	require.Equal(t, []string{"laptop"}, keysOf(fake.keys))
}

// Whatever goes wrong, the VM and its key are deleted, and only those.
func TestCreateCleansUp(t *testing.T) {
	tests := map[string]struct {
		change func(*fakeExe, *Provider)
		want   string
	}{
		"new fails after making the VM": {
			func(f *fakeExe, _ *Provider) { f.instead["new"] = answer{504, `{"error":"too slow"}`} }, "too slow",
		},
		"a later step of new fails": {
			func(f *fakeExe, _ *Provider) {
				f.instead["new"] = answer{200, `{"vm_name":"` + vmName + `","egress_policy":"integrations","error":"no disk"}`}
			}, "no disk",
		},
		"outbound traffic is open": {
			func(f *fakeExe, _ *Provider) {
				f.instead["new"] = answer{200, `{"vm_name":"` + vmName + `","egress_policy":"all"}`}
			}, `egress policy "all"`,
		},
		"email stays on": {
			func(f *fakeExe, _ *Provider) {
				f.instead["share receive-email "+vmName+" --reply"] = answer{200, `{}`}
			}, `reply policy is "all"`,
		},
		"an integration is attached": {
			func(f *fakeExe, _ *Provider) { f.attached = attachedTwo }, "detach these integrations from Ivaldi's VMs in exe.dev: models",
		},
		"the list of integrations is missing": {
			func(f *fakeExe, _ *Provider) { f.attached = `{}` }, "the answer has no list",
		},
		"the list of integrations is null": {
			func(f *fakeExe, _ *Provider) { f.attached = `{"integrations":null}` }, "the answer has no list",
		},
		"the key is refused in the answer": {
			func(f *fakeExe, _ *Provider) { f.instead["ssh-key add"] = answer{200, `{"error":"bad key"}`} }, "bad key",
		},
		"the host key is not exe.dev's": {
			func(_ *fakeExe, p *Provider) { p.hostKeys = hostKeys }, "not one that exe.dev publishes",
		},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			fake := newFake()
			provider, _ := fake.start(t)
			test.change(fake, provider)
			_, err := provider.Create(t.Context(), sandbox.Spec{SessionID: "ses_01ABC", Profile: workerapi.WorkerProfile{Base: "image"}}, newSigner(t).PublicKey())
			require.ErrorContains(t, err, test.want)
			require.Equal(t, []string{"mine"}, keysOf(fake.vms))
			require.Equal(t, []string{"laptop"}, keysOf(fake.keys))
		})
	}
}

func TestCreateWithRefusedToken(t *testing.T) {
	for _, status := range []int{401, 403} {
		fake := newFake()
		provider, _ := fake.start(t)
		fake.instead["share receive-email"] = answer{status, `{"error":"command not allowed by token permissions"}`}
		_, err := provider.Create(t.Context(), sandbox.Spec{SessionID: "ses_01ABC", Profile: workerapi.WorkerProfile{Base: "image"}}, newSigner(t).PublicKey())
		require.ErrorIs(t, err, sandbox.ErrKeyRefused)
		require.ErrorContains(t, err, "command not allowed by token permissions")
	}
}

func keysOf[V any](m map[string]V) []string {
	names := make([]string, 0, len(m))
	for name := range m {
		names = append(names, name)
	}
	return names
}
