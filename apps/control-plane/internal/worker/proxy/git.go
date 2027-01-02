package proxy

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ivaldibuild/ivaldi/pkg/httplog"
	"github.com/ivaldibuild/ivaldi/pkg/logging"
)

const (
	uploadPack  = "git-upload-pack"
	receivePack = "git-receive-pack"
)

// git serves the three requests of Git's smart HTTP protocol for the
// Session's Sources: https://git-scm.com/docs/http-protocol.
func (s *session) git(rw http.ResponseWriter, r *http.Request, path string) {
	source, endpoint, _ := strings.Cut(path, "/")
	remote := s.remotes[source]
	if remote == nil {
		http.Error(rw, "the Session has no such Source", http.StatusNotFound)
		return
	}
	token := s.gitToken(source)
	if token == "" {
		httplog.Annotate(r.Context(), logging.F("error", errNoToken))
		http.Error(rw, errNoToken.Error(), http.StatusBadGateway)
		return
	}
	target := remote.JoinPath(endpoint)
	switch service := r.URL.Query().Get("service"); {
	case r.Method == http.MethodGet && endpoint == "info/refs" && (service == uploadPack || service == receivePack):
		target.RawQuery = "service=" + service
	case r.Method == http.MethodPost && endpoint == uploadPack:
	case r.Method == http.MethodPost && endpoint == receivePack:
		if !s.checkPush(rw, r, source) {
			return
		}
	default:
		http.Error(rw, "only Git fetches and pushes are allowed", http.StatusForbidden)
		return
	}
	basic := base64.StdEncoding.EncodeToString([]byte("x-access-token:" + token))
	s.forward(rw, r, target, func(h http.Header) { h.Set("Authorization", "Basic "+basic) }, s.transport)
}

func (s *session) gitToken(source string) string {
	for _, credential := range s.Credentials().Git {
		if slices.Contains(credential.Sources, source) {
			return credential.Token
		}
	}
	return ""
}

// checkPush reads the push's commands and puts them back in the body. When a
// ref is outside the Session's branches it refuses the whole push, in Git's
// own terms so that the harness sees why, and returns false.
func (s *session) checkPush(rw http.ResponseWriter, r *http.Request, source string) bool {
	if r.Header.Get("Content-Encoding") != "" {
		http.Error(rw, "a push may not be compressed", http.StatusUnsupportedMediaType)
		return false
	}
	push, err := readPush(r.Body)
	if err != nil {
		http.Error(rw, err.Error(), http.StatusBadRequest)
		return false
	}
	refused := slices.DeleteFunc(slices.Clone(push.refs), func(ref string) bool { return s.mayPush(source, ref) })
	reason := "this Session may push only to " + strings.TrimPrefix(s.branches, "refs/heads/")
	if continued := s.continued[source]; continued != "" {
		reason += " and " + continued
	}
	if !s.MayPush() {
		refused, reason = push.refs, "this Session may not push before a person approves its plan"
	}
	if len(refused) == 0 {
		r.Body = struct {
			io.Reader
			io.Closer
		}{io.MultiReader(bytes.NewReader(push.raw), r.Body), r.Body}
		return true
	}
	httplog.Annotate(r.Context(), logging.F("refused_refs", refused))
	if err := s.discard(rw, r.Body); err != nil {
		httplog.Annotate(r.Context(), logging.F("error", err))
		panic(http.ErrAbortHandler) // closes the connection
	}
	if !push.has("report-status") && !push.has("report-status-v2") {
		http.Error(rw, reason, http.StatusForbidden)
		return false
	}
	rw.Header().Set("Content-Type", "application/x-git-receive-pack-result")
	rw.Header().Set("Cache-Control", "no-cache")
	_, _ = rw.Write(push.refusal(reason))
	return false
}

// discard reads the rest of a refused push, because Git reads the answer only
// after sending the whole pack. Past its limits it returns an error.
func (s *session) discard(rw http.ResponseWriter, body io.Reader) error {
	control := http.NewResponseController(rw)
	if err := control.SetReadDeadline(time.Now().Add(s.refusedTime)); err != nil {
		return err
	}
	n, err := io.Copy(io.Discard, io.LimitReader(body, s.refusedBytes+1))
	if err != nil {
		return fmt.Errorf("read a refused push: %w", err)
	}
	if n > s.refusedBytes {
		return errors.New("read a refused push: it is too large")
	}
	return control.SetReadDeadline(time.Time{})
}

// mayPush allows the Session's own branches, and in a Source whose pull
// request it continues, that one branch too.
func (s *session) mayPush(source, ref string) bool {
	if continued := s.continued[source]; continued != "" && ref == "refs/heads/"+continued {
		return true
	}
	branch, ok := strings.CutPrefix(ref, s.branches)
	return ok && branch != "" && !slices.ContainsFunc(strings.Split(branch, "/"), func(part string) bool {
		return part == "" || strings.HasPrefix(part, ".")
	}) && !strings.Contains(branch, "..")
}

const (
	// maxCommands bounds what is held in memory to check a push.
	maxCommands = 1 << 20
	// maxPacket is the longest pkt-line, its 4-byte length included.
	maxPacket = 65520
	// maxRef is far above what GitHub allows for a ref's name.
	maxRef = 4096

	// A refused push larger or slower than this loses its connection instead
	// of getting the reason.
	maxRefusedBytes = 256 << 20
	maxRefusedTime  = time.Minute
)

var (
	errPush = errors.New("malformed or unsupported push")

	pushCommand = regexp.MustCompile(`^(?:[0-9a-f]{40} [0-9a-f]{40}|[0-9a-f]{64} [0-9a-f]{64}) (refs/[^\x00-\x20\x7f]+)$`)
	shallowLine = regexp.MustCompile(`^shallow (?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// push is the part of a receive-pack request before its pack.
type push struct {
	raw          []byte
	refs         []string
	capabilities []string
}

// readPush reads up to the flush that ends the commands. Anything it does
// not recognize is an error, signed pushes included, so that Git never sees
// a command that was not checked. Before a large push, Git probes with a
// request holding no commands, which is valid.
func readPush(r io.Reader) (*push, error) {
	p := &push{}
	for {
		start := len(p.raw)
		if err := p.read(r, 4); err != nil {
			return nil, err
		}
		size, err := strconv.ParseUint(string(p.raw[start:]), 16, 16)
		if err != nil || size > maxPacket || size != 0 && size <= 4 {
			return nil, errPush
		}
		if size == 0 {
			return p, nil
		}
		if err := p.read(r, int(size)-4); err != nil {
			return nil, err
		}
		line, capabilities, _ := strings.Cut(string(p.raw[start+4:]), "\x00")
		if len(p.refs) == 0 {
			p.capabilities = strings.Fields(capabilities)
		}
		line = strings.TrimSuffix(line, "\n")
		if match := pushCommand.FindStringSubmatch(line); match != nil && len(match[1]) <= maxRef {
			p.refs = append(p.refs, match[1])
		} else if !shallowLine.MatchString(line) {
			return nil, errPush
		}
	}
}

func (p *push) read(r io.Reader, n int) error {
	start := len(p.raw)
	if start+n > maxCommands {
		return fmt.Errorf("%w: too many refs", errPush)
	}
	p.raw = append(p.raw, make([]byte, n)...)
	if _, err := io.ReadFull(r, p.raw[start:]); err != nil {
		return errPush
	}
	return nil
}

func (p *push) has(capability string) bool { return slices.Contains(p.capabilities, capability) }

// refusal is the report-status answer that rejects every ref.
func (p *push) refusal(reason string) []byte {
	var report []byte
	report = appendPacket(report, "unpack ok\n")
	for _, ref := range p.refs {
		report = appendPacket(report, "ng "+ref+" "+reason+"\n")
	}
	report = append(report, "0000"...)
	if !p.has("side-band-64k") {
		return report
	}
	var out []byte
	for chunk := range slices.Chunk(report, maxPacket-5) {
		out = appendPacket(out, "\x01"+string(chunk))
	}
	return append(out, "0000"...)
}

func appendPacket(b []byte, line string) []byte {
	return fmt.Appendf(b, "%04x%s", len(line)+4, line)
}
