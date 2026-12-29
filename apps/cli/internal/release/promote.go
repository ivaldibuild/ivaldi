package release

import (
	"fmt"
	"io"
	"slices"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

func promoteCommand(a *app.App) *cobra.Command {
	var to string
	cmd := &cobra.Command{
		Use:   "promote RELEASE_ID",
		Short: "Deploy a Release to the next Environments of its Lifecycle",
		Long: `Deploy a published Release, with the Builds it already has, to the next
Environments of its Lifecycle: from staging to production, for example. A
Release that hasn't been deployed anywhere goes to the first ones.

It deploys to every Target the Application is placed on there. A Deployment
that needs approval waits for it. The command returns once the Deployments are
requested, without waiting for them to finish.

With --to, it refuses any Environment but the one you name, so a pipeline that
means production never deploys to staging again.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, err := c.ReleaseProgressWithResponse(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := client.Check(resp, resp.JSON200 != nil); err != nil {
				return err
			}
			progress := resp.JSON200.Data
			environments, err := promoteTo(progress, to)
			if err != nil {
				return err
			}
			for _, warning := range problems(progress, environments) {
				fmt.Fprintln(cmd.ErrOrStderr(), "Warning: "+warning)
			}

			where := map[string]string{}
			var targets []string
			for _, e := range environments {
				for _, t := range e.Targets {
					if slices.Contains(e.PromotableTargetIds, t.Id) {
						targets = append(targets, t.Id)
						where[t.Id] = e.DisplayName + ", " + t.DisplayName
					}
				}
			}
			requested, err := c.RequestDeploymentsWithResponse(cmd.Context(), args[0], apiclient.RequestDeploymentsJSONRequestBody{TargetIds: targets})
			if err != nil {
				return err
			}
			if err := client.Check(requested, requested.JSON201 != nil); err != nil {
				return err
			}
			deployments := requested.JSON201.Data
			return a.Print(cmd, deployments, func(w io.Writer) {
				for _, d := range deployments {
					status := string(d.Status)
					if d.Status == apiclient.DeploymentSnapshotStatusAwaitingApproval {
						status = "waiting for approval"
					}
					fmt.Fprintf(w, "Deployment %s to %s is %s.\n", d.Id, where[d.TargetId], status)
				}
			})
		},
	}
	cmd.Flags().StringVar(&to, "to", "", "the slug or ID of the Environment to promote to (default: the next ones)")
	return cmd
}

// promoteTo returns the Environments to deploy to: the one named, or the next
// ones when none is. It fails, saying why, when the Release can't go there.
func promoteTo(progress apiclient.ReleaseProgress, to string) ([]apiclient.EnvironmentProgress, error) {
	var next []apiclient.EnvironmentProgress
	for _, phase := range progress.Phases {
		for _, e := range phase.Environments {
			if to == "" {
				if slices.Contains(progress.NextEnvironmentIds, e.Id) {
					next = append(next, e)
				}
				continue
			}
			if e.Slug != to && e.Id != to {
				continue
			}
			if phase.Reason != "" {
				return nil, fmt.Errorf("can't promote to %s: %s", e.DisplayName, phase.Reason)
			}
			if len(e.PromotableTargetIds) == 0 {
				return nil, fmt.Errorf("can't promote to %s: %s", e.DisplayName, nothingToPromote(progress, e))
			}
			return []apiclient.EnvironmentProgress{e}, nil
		}
	}
	if to != "" {
		return nil, fmt.Errorf("the release's lifecycle has no environment %q", to)
	}
	if len(next) == 0 {
		return nil, fmt.Errorf("nothing to promote: %s", progress.Reason)
	}
	return next, nil
}

// nothingToPromote says why no Target in an Environment whose phase is open
// is left to deploy to.
func nothingToPromote(progress apiclient.ReleaseProgress, e apiclient.EnvironmentProgress) string {
	switch {
	case len(e.Targets) == 0:
		return "the application is not placed on a target there"
	case !e.ExecutionEnabled:
		return "the environment does not execute deployments"
	case !slices.ContainsFunc(e.Targets, func(t apiclient.TargetProgress) bool { return !t.Current }):
		return "the release already runs there"
	case progress.Reason != "":
		return progress.Reason
	}
	return "the release is already on its way there"
}

// problems says what went wrong with the Release in the Environments before
// those it is promoted to. They don't stop it: the Release was healthy once.
func problems(progress apiclient.ReleaseProgress, to []apiclient.EnvironmentProgress) []string {
	what := map[apiclient.TargetProgressProblem]string{
		apiclient.TargetProgressProblemDegraded:   "became degraded",
		apiclient.TargetProgressProblemFailed:     "failed to deploy again",
		apiclient.TargetProgressProblemRolledBack: "was rolled back",
	}
	var out []string
	for _, phase := range progress.Phases {
		for _, e := range phase.Environments {
			if slices.ContainsFunc(to, func(t apiclient.EnvironmentProgress) bool { return t.Id == e.Id }) {
				return out
			}
			for _, t := range e.Targets {
				if t.Problem != nil {
					out = append(out, fmt.Sprintf("the release was healthy in %s, but later %s on %s.", e.DisplayName, what[*t.Problem], t.DisplayName))
				}
			}
		}
	}
	return out
}
