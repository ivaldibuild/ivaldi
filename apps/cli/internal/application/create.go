package application

import (
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"

	"github.com/ivaldibuild/ivaldi/pkg/optional"
	"github.com/ivaldibuild/ivaldi/pkg/slug"
)

func createCommand(a *app.App) *cobra.Command {
	var project, name, slugFlag, team, source, lifecycle string
	var setup setupFlags
	var ifNotExists bool
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create an Application in a Project, with its starting Channels and artifacts",
		Long: "Create an Application in a Project. Its slug and owning Team default to a slug\n" +
			"derived from the name and the Project's owning Team. It gets a default Channel,\n" +
			"and --release-channels and --artifact add starting Channels and declared\n" +
			"artifacts in the same request.\n\n" +
			"With --if-not-exists, an active Application with the same slug in the Project\n" +
			"is printed as if it were just created, so CI can run the command every time. It\n" +
			"fails if that Application differs from what was asked: its name, or --team,\n" +
			"--source, or --lifecycle when they are given. Channels and artifacts the setup\n" +
			"asks for are created when missing and must match when present.",
		Example: "  # A standard Application with stable and beta Channels and an image\n" +
			"  ivaldictl application create --project prj_01H... --name Payments API \\\n" +
			"    --release-channels stable-and-prerelease \\\n" +
			"    --artifact name=api,kind=container_image,published=ghcr.io/acme/api,registry=reg_01H...",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			setupBody, err := setup.body()
			if err != nil {
				return err
			}
			body := apiclient.CreateApplicationJSONRequestBody{
				DisplayName:        name,
				Slug:               optional.Of(slugFlag),
				OwnerTeamId:        optional.Of(team),
				SourceId:           optional.Of(source),
				DefaultLifecycleId: optional.Of(lifecycle),
				Setup:              setupBody,
			}

			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, err := c.CreateApplicationWithResponse(cmd.Context(), project, body)
			if err != nil {
				return err
			}
			err = client.Check(resp, resp.JSON201 != nil)
			var refused *client.Error
			switch {
			case err == nil:
				return printCreated(a, cmd, resp.JSON201.Data, "is active")
			case !ifNotExists || !errors.As(err, &refused) || refused.Status != http.StatusConflict:
				return err
			}

			// The slug is taken in the Project: by the Application asked for, if it matches.
			s := slugFlag
			if s == "" {
				s = slug.Create(name)
			}
			existing, lookupErr := existingApplication(cmd.Context(), c, project, s)
			if lookupErr != nil {
				return fmt.Errorf("%w; looking for the Application with slug %s: %w", err, s, lookupErr)
			}
			if existing == nil {
				return err
			}
			asked := wanted{name: name, team: team, source: source, lifecycle: lifecycle}
			if diff := asked.differences(*existing); diff != "" {
				return fmt.Errorf("application %s already exists in Project %s, but %s", s, project, diff)
			}
			if setupBody != nil {
				if err := ensureSetup(cmd.Context(), c, *existing, *setupBody); err != nil {
					return fmt.Errorf("application %s already exists in Project %s, but %w", s, project, err)
				}
			}
			return printCreated(a, cmd, *existing, "already exists")
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&project, "project", "", "The Project's ID (required)")
	fl.StringVar(&name, "name", "", "The Application's display name (required)")
	fl.StringVar(&slugFlag, "slug", "", "URL slug; derived from the name when omitted")
	fl.StringVar(&team, "team", "", "The owning Team's ID; the Project's owning Team when omitted")
	fl.StringVar(&source, "source", "", "The ID of the Source the Application is built from")
	fl.StringVar(&lifecycle, "lifecycle", "", "The ID of the Lifecycle the default Channel follows; the Workspace's default Lifecycle when omitted")
	fl.StringVar(&setup.channels, "release-channels", "", "Starting Channels: default, or stable-and-prerelease to add a Channel for pre-release versions")
	fl.StringVar(&setup.prereleaseTag, "prerelease-tag", "", "The pre-release tag and slug of the additional Channel; beta when omitted")
	fl.StringArrayVar(&setup.artifacts, "artifact", nil, "Declare an artifact as name=...,kind=...,published=...,registry=...,required=...; repeat for each. kind is container_image, helm_chart, archive, or binary; required defaults to true")
	fl.BoolVar(&ifNotExists, "if-not-exists", false, "Print the active Application with the same slug in the Project instead of failing, if it matches")
	_ = cmd.MarkFlagRequired("project")
	_ = cmd.MarkFlagRequired("name")
	return cmd
}

// printCreated writes an Application and its default Channel as JSON, the
// same whether it was just created or already existed, or for -o text, a
// summary saying which.
func printCreated(a *app.App, cmd *cobra.Command, created apiclient.CreatedApplication, state string) error {
	return a.Print(cmd, created, func(w io.Writer) {
		fmt.Fprintf(w, "Application %s (%s) %s, with default Channel %s (%s).\n",
			created.Application.DisplayName, created.Application.Id, state,
			created.DefaultChannel.DisplayName, created.DefaultChannel.Id)
	})
}
