package worker

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/proxy"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
	"github.com/ivaldibuild/ivaldi/pkg/redact"
	w "github.com/ivaldibuild/ivaldi/pkg/workerapi"
)

// Reasons a Session fails before its harness starts.
const (
	reasonClone = "clone_failed"
	reasonSetup = "setup_failed"
)

const (
	// maxStepOutput is how much of the end of a command's output its event
	// carries.
	maxStepOutput = 32 * 1024
	// tailBytes is how much is kept to mask. What exceeds maxStepOutput
	// leaves room for a credential that the cut went through.
	tailBytes = 2 * maxStepOutput
)

// stepError is a command that failed, as opposed to a sandbox that did.
type stepError struct {
	reason string
	detail string
}

func (e *stepError) Error() string { return e.reason + ": " + e.detail }

// preparation gets a sandbox ready for the harness. Its commands run detached
// from the SSH connection, so a dropped connection does not end them.
type preparation struct {
	sandbox sandbox.Sandbox
	session w.ClaimedSession
	mask    *redact.Masker
	events  chan<- Event
	dir     string // holds every Source's checkout
}

// prepare clones the Session's Sources, creates its branch in each, and runs
// the Sandbox Profile's setup commands. The result's dir holds the checkouts. The error is a *stepError when a command failed.
func prepare(ctx context.Context, in Input, mask *redact.Masker, events chan<- Event) (*preparation, error) {
	p := &preparation{sandbox: in.Sandbox, session: in.Session, mask: mask, events: events}
	made, err := p.run(ctx, sandbox.Command{Args: []string{"sh", "-c", `mkdir -p "$HOME/work" && cd "$HOME/work" && pwd`}})
	if err != nil {
		return nil, err
	}
	p.dir = strings.TrimSpace(made.output)
	if made.exitCode != 0 || !path.IsAbs(p.dir) {
		return nil, fmt.Errorf("create the working directory: exit %d: %s", made.exitCode, made.output)
	}
	if err := p.checkouts(ctx); err != nil {
		return nil, err
	}
	for _, command := range p.session.Profile.Setup {
		_, err := p.step(ctx, reasonSetup, map[string]any{"step": "setup", "command": command}, sandbox.Command{
			Args: slices.Concat([]string{"env"}, ProxyEnvironment(p.sandbox), []string{"sh", "-c", command}),
			Dir:  p.dir,
		})
		if err != nil {
			return nil, err
		}
	}
	return p, nil
}

// checkouts clones every Source before it creates a branch in any, because
// only then is it known whether the base ref exists at all.
func (p *preparation) checkouts(ctx context.Context) error {
	name := cmp.Or(p.session.AgentName, "Ivaldi Agent")
	email := cmp.Or(p.session.AgentID, p.session.ID) + "@noreply.ivaldi.build"
	for _, source := range p.session.Sources {
		if !filepath.IsLocal(source.Path) {
			return &stepError{reasonClone, fmt.Sprintf("Source %s has the unusable path %q", source.ID, source.Path)}
		}
		// The remote keeps the tunnel's address, so the harness's own fetches
		// and pushes go through the proxy too.
		remote := "http://" + p.sandbox.ProxyAddr() + proxy.GitPath + source.ID + "/"
		_, err := p.git(ctx, map[string]any{"step": "clone", "source": source.ID}, p.dir,
			"clone", "--filter=blob:none", "--no-checkout",
			"--config", "user.name="+name, "--config", "user.email="+email, "--", remote, source.Path)
		if err != nil {
			return err
		}
	}

	base := cmp.Or(p.session.BaseRef, "HEAD")
	commits := make([]string, len(p.session.Sources))
	found := false
	for i, source := range p.session.Sources {
		ref := base
		if source.Branch != "" {
			ref = "refs/heads/" + source.Branch
		}
		commit, err := p.resolve(ctx, source, ref)
		if err != nil {
			return err
		}
		if commit == "" && source.Branch != "" {
			return p.refuse(ctx, map[string]any{"step": "checkout", "source": source.ID, "base_ref": source.Branch},
				fmt.Sprintf("the branch %s no longer exists", source.Branch))
		}
		commits[i] = commit
		found = found || commit != ""
	}
	if len(commits) > 0 && !found {
		return p.refuse(ctx, map[string]any{"step": "checkout", "base_ref": base},
			fmt.Sprintf("%s is not a branch, tag or commit in any of the Session's Sources", base))
	}

	for i, source := range p.session.Sources {
		fields := map[string]any{"step": "checkout", "source": source.ID, "base_ref": cmp.Or(source.Branch, base)}
		if commits[i] == "" {
			commit, err := p.resolve(ctx, source, "HEAD")
			if err != nil {
				return err
			}
			if commit == "" {
				return p.refuse(ctx, fields, "the repository has no default branch to start from")
			}
			commits[i] = commit
			fields["base_ref"], fields["base_ref_missing"] = "HEAD", true
		}
		fields["commit"] = commits[i]
		if _, err := p.git(ctx, fields, path.Join(p.dir, source.Path), "checkout", "--no-track", "-b", p.session.BranchIn(source), commits[i]); err != nil {
			return err
		}
	}
	return nil
}

// resolveScript prints the commit that a remote branch, a tag, or any other
// name for a commit stands for, in that order.
const resolveScript = `for ref in "refs/remotes/origin/${1#refs/heads/}" "refs/tags/$1" "$1"; do
	git rev-parse --verify --quiet "$ref^{commit}" 2>/dev/null && exit
done
exit 1`

var commitID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

// resolve returns "" when the Source has no such ref.
func (p *preparation) resolve(ctx context.Context, source w.CloneSource, ref string) (string, error) {
	done, err := p.run(ctx, sandbox.Command{Args: []string{"sh", "-c", resolveScript, "sh", ref}, Dir: path.Join(p.dir, source.Path)})
	if err != nil {
		return "", err
	}
	commit := strings.TrimSpace(done.output)
	if done.exitCode != 0 || !commitID.MatchString(commit) {
		return "", nil
	}
	return commit, nil
}

func (p *preparation) git(ctx context.Context, fields map[string]any, dir string, args ...string) (outcome, error) {
	fields["command"] = "git " + strings.Join(args, " ")
	return p.step(ctx, reasonClone, fields, sandbox.Command{Args: append([]string{"env", "GIT_TERMINAL_PROMPT=0", "git"}, args...), Dir: dir})
}

// step runs one command between two setup events: one when it starts, and one
// with its exit code and the end of its output.
func (p *preparation) step(ctx context.Context, reason string, fields map[string]any, cmd sandbox.Command) (outcome, error) {
	if err := p.emit(ctx, fields, nil); err != nil {
		return outcome{}, err
	}
	done, err := p.run(ctx, cmd)
	if err != nil {
		return outcome{}, err
	}
	result := map[string]any{"exit_code": done.exitCode, "output": done.output}
	if done.truncated {
		result["truncated"] = true
	}
	if err := p.emit(ctx, fields, result); err != nil {
		return outcome{}, err
	}
	if done.exitCode != 0 {
		return done, &stepError{reason, fmt.Sprintf("%s: exit %d", fields["command"], done.exitCode)}
	}
	return done, nil
}

// refuse records why the Sources cannot be checked out.
func (p *preparation) refuse(ctx context.Context, fields map[string]any, why string) error {
	if err := p.emit(ctx, fields, map[string]any{"error": why}); err != nil {
		return err
	}
	return &stepError{reasonClone, why}
}

func (p *preparation) emit(ctx context.Context, fields, more map[string]any) error {
	body := make(map[string]any, len(fields)+len(more))
	for _, from := range []map[string]any{fields, more} {
		for key, value := range from {
			body[key] = value
		}
	}
	return send(ctx, p.events, Event{Kind: "setup", Body: body})
}

type outcome struct {
	output    string // masked
	truncated bool
	exitCode  int
}

func (p *preparation) run(ctx context.Context, cmd sandbox.Command) (outcome, error) {
	id, err := p.sandbox.Start(ctx, cmd)
	if err != nil {
		return outcome{}, err
	}
	log, err := p.sandbox.Follow(ctx, id, 0)
	if err != nil {
		return outcome{}, err
	}
	defer log.Close()
	var end tail
	if _, err := io.Copy(&end, log); err != nil {
		return outcome{}, fmt.Errorf("read a command's output: %w", err)
	}
	code, err := p.sandbox.ExitCode(ctx, id)
	if err != nil {
		return outcome{}, err
	}
	output, truncated := end.masked(p.mask)
	return outcome{output: output, truncated: truncated, exitCode: code}, nil
}

// tail keeps the end of what is written to it.
type tail struct {
	kept []byte
	cut  bool
}

func (t *tail) Write(b []byte) (int, error) {
	t.kept = append(t.kept, b...)
	if extra := len(t.kept) - tailBytes; extra > 0 {
		t.kept = append(t.kept[:0], t.kept[extra:]...)
		t.cut = true
	}
	return len(b), nil
}

func (t *tail) masked(mask *redact.Masker) (string, bool) {
	// PostgreSQL cannot store a NUL in JSON.
	text := mask.Mask(strings.ReplaceAll(string(t.kept), "\x00", ""))
	if t.cut {
		// The cut may have gone through a credential, leaving the end of it
		// at the start, where masking cannot recognize it.
		text = lastUTF8(text, max(0, len(text)-mask.Longest()))
	}
	text = strings.ToValidUTF8(text, "\uFFFD")
	return lastUTF8(text, maxStepOutput), t.cut || len(text) > maxStepOutput
}

// failureReason is what the Session reports when prepare returned err.
func failureReason(err error) string {
	if step, ok := errors.AsType[*stepError](err); ok {
		return step.reason
	}
	return "sandbox_failed"
}
