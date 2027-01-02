package worker

import (
	"context"
	"errors"
	"fmt"
	"path"

	"github.com/ivaldibuild/ivaldi-control-plane/internal/worker/sandbox"
)

// publishScript pushes the branch $1 when it has commits that the remote
// lacks. The harness may have pushed it already, or switched away from it. Other
// people may have pushed to the branch of a pull request that it continues ($2),
// and then its commits go on top of theirs.
const publishScript = `branch="refs/heads/$1"
git rev-parse --verify --quiet "$branch" >/dev/null || exit 0
new=$(git rev-list -n 1 "$branch" --not --remotes) || exit
test -n "$new" || exit 0
git push origin "$branch:$branch" && exit
test -n "$2" && git fetch origin "+$branch:refs/remotes/origin/$1" &&
	git rebase --autostash "refs/remotes/origin/$1" "$1" && exec git push origin "$branch:$branch"
exit 1`

// publish pushes what the Session committed, because its sandbox is about to
// be deleted. It tries every Source, and says which could not be pushed.
func publish(ctx context.Context, in Input, p *preparation) error {
	ctx, cancel := context.WithTimeout(ctx, publishTimeout)
	defer cancel()
	var failed error
	for _, source := range in.Session.Sources {
		done, err := p.run(ctx, sandbox.Command{
			Args: []string{"env", "GIT_TERMINAL_PROMPT=0", "sh", "-c", publishScript, "sh", in.Session.BranchIn(source), source.Branch},
			Dir:  path.Join(p.dir, source.Path),
		})
		if err == nil && done.exitCode != 0 {
			err = fmt.Errorf("exit %d: %s", done.exitCode, done.output)
		}
		if err != nil {
			failed = errors.Join(failed, fmt.Errorf("push %s: %w", source.Path, err))
		}
	}
	return failed
}
