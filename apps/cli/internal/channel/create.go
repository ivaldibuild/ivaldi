package channel

import (
	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"

	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

func createCommand(a *app.App) *cobra.Command {
	var application, name, slug, description, lifecycle string
	var rules ruleFlags
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Add a Channel to an Application, with its rules",
		Long: "Add a Channel to an Application. Its rules come from the rule flags: a version\n" +
			"rule from --version or --version-pattern, a git_ref rule from --git-ref, or both,\n" +
			"each checking --artifact's Build when it is given. Without rules, the Channel\n" +
			"admits every Release. Add more with ivaldictl channel rule add.",
		Example: "  ivaldictl channel create --application payments --name Hotfix --lifecycle lfc_fast \\\n" +
			"    --git-ref 'refs/heads/hotfix/**'\n" +
			"  ivaldictl channel create --application payments --name Betas --lifecycle lfc_std \\\n" +
			"    --version '[2.0,3.0)' --pre-release '^beta'",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			bodies, err := rules.rules()
			if err != nil {
				return err
			}
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			if err := rules.scope(cmd.Context(), c, application, bodies); err != nil {
				return err
			}
			body := apiclient.CreateChannelJSONRequestBody{
				DisplayName: name,
				Slug:        optional.Of(slug),
				Description: optional.Of(description),
				LifecycleId: lifecycle,
			}
			if len(bodies) > 0 {
				body.Rules = &bodies
			}
			resp, err := c.CreateChannelWithResponse(cmd.Context(), application, body)
			if err != nil {
				return err
			}
			if err := client.Check(resp, resp.JSON201 != nil); err != nil {
				return err
			}
			return printChannel(a, cmd, c, resp.JSON201.Data)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&application, "application", "", "The Application's ID or slug (required)")
	fl.StringVar(&name, "name", "", "The Channel's display name, at least 3 characters (required)")
	fl.StringVar(&slug, "slug", "", "URL slug; derived from the name when omitted")
	fl.StringVar(&description, "description", "", "What the Channel is for")
	fl.StringVar(&lifecycle, "lifecycle", "", "The ID of the Lifecycle its Releases follow, in the Application's Workspace (required)")
	rules.register(fl)
	_ = cmd.MarkFlagRequired("application")
	_ = cmd.MarkFlagRequired("name")
	_ = cmd.MarkFlagRequired("lifecycle")
	return cmd
}
