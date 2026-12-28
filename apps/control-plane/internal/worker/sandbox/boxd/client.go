package boxd

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox/boxd/boxdapi"
)

const (
	// DefaultAPIURL is boxd's API in its home region.
	DefaultAPIURL = "https://boxd.sh:9443"
	apiPort       = "9443"

	// maxOutput bounds what is kept of each output of a command.
	maxOutput = 64 * 1024
)

// connect prepares the client. It dials on the first call. refused, unless nil,
// is called when boxd refuses the key.
func connect(apiURL string, key func() (string, error), refused func()) (*grpc.ClientConn, error) {
	u, err := url.Parse(apiURL)
	if err != nil || u.Hostname() == "" || (u.Scheme != "https" && u.Scheme != "http") {
		return nil, fmt.Errorf("boxd: %q is not an absolute URL", apiURL)
	}
	target := u.Host
	if u.Port() == "" {
		target += ":" + apiPort
	}
	secure := u.Scheme == "https"
	transport := insecure.NewCredentials()
	if secure {
		transport = credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})
	}
	return grpc.NewClient(target,
		grpc.WithTransportCredentials(transport),
		grpc.WithPerRPCCredentials(bearer{key: key, secure: secure}),
		grpc.WithChainUnaryInterceptor(func(ctx context.Context, method string, in, out any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			err := invoke(ctx, method, in, out, cc, opts...)
			if code := status.Code(err); code != codes.Unauthenticated && code != codes.PermissionDenied {
				return err
			}
			if refused != nil {
				refused()
			}
			return fmt.Errorf("%w: %w", sandbox.ErrKeyRefused, err)
		}),
		// As boxd's own clients do, so that a dead connection ends a call.
		grpc.WithKeepaliveParams(keepalive.ClientParameters{Time: 45 * time.Second, Timeout: 20 * time.Second}),
	)
}

// bearer sends the API key with each call, reading it again every time so that
// a replaced key needs no restart.
type bearer struct {
	key    func() (string, error)
	secure bool
}

func (b bearer) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	key, err := b.key()
	if err != nil {
		return nil, status.Errorf(codes.Unauthenticated, "read the boxd API key: %v", err)
	}
	return map[string]string{"authorization": "Bearer " + key}, nil
}

func (b bearer) RequireTransportSecurity() bool { return b.secure }

// exec runs a command line in the machine and returns its standard output.
func (p *Provider) exec(ctx context.Context, vm, command string) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := p.api.Exec(ctx)
	if err != nil {
		return "", err
	}
	// io.EOF means that the call already failed, for the reason Recv gives.
	if err := stream.Send(&boxdapi.ExecChunk{VmId: vm, Command: command}); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if err := stream.CloseSend(); err != nil {
		return "", err
	}
	var stdout, stderr bytes.Buffer
	var exit int32
	for {
		chunk, err := stream.Recv()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return "", err
		}
		exit = chunk.GetExitCode()
		out := &stdout
		if chunk.GetIsStderr() {
			out = &stderr
		}
		out.Write(chunk.GetData()[:min(len(chunk.GetData()), maxOutput-out.Len())])
	}
	if exit != 0 {
		return "", fmt.Errorf("exit code %d: %s", exit, strings.TrimSpace(stderr.String()))
	}
	return stdout.String(), nil
}

// quote makes s one word of a shell command line.
func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
