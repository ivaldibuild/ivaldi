package worker

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// A person may push to a pull request's branch while a Session works on it.
func TestPublishPutsCommitsOnTopOfOthers(t *testing.T) {
	dir := t.TempDir()
	run := func(repo string, args ...string) string {
		t.Helper()
		cmd := exec.Command(args[0], args[1:]...)
		cmd.Dir = filepath.Join(dir, repo)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.com", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.com")
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return string(out)
	}
	commit := func(repo, file string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, repo, file), []byte(file), 0o600))
		run(repo, "git", "add", ".")
		run(repo, "git", "commit", "-qm", file)
	}
	const branch = "ivaldi/ses_0/fix"
	run("", "git", "init", "-q", "--bare", "origin")
	run("", "git", "clone", "-q", "origin", "person")
	run("person", "git", "checkout", "-qb", branch)
	commit("person", "first")
	run("person", "git", "push", "-q", "origin", branch)
	run("", "git", "clone", "-q", "-b", branch, "origin", "session")

	commit("session", "agent")
	commit("person", "person")
	run("person", "git", "push", "-q", "origin", branch)
	run("session", "sh", "-c", publishScript, "sh", branch, branch)
	require.Equal(t, "agent\nperson\nfirst\n", run("origin", "git", "log", "--format=%s", branch))
	run("session", "sh", "-c", publishScript, "sh", branch, branch) // nothing is left
}
