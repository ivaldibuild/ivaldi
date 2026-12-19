package channel

import (
	"errors"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

func updateCommand(a *app.App) *cobra.Command {
	var name, slug, description, lifecycle string
	cmd := &cobra.Command{
		Use:   "update CHANNEL",
		Short: "Change a Channel's name, slug, description, or Lifecycle, by its ID",
		Long: "Change a Channel. An empty --description removes it. A new --lifecycle is set\n" +
			"after the other changes, in a call of its own. Change rules with ivaldictl\n" +
			"channel rule.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			fl := cmd.Flags()
			var body apiclient.UpdateChannelJSONRequestBody
			if fl.Changed("name") {
				body.DisplayName = &name
			}
			if fl.Changed("slug") {
				body.Slug = &slug
			}
			if fl.Changed("description") {
				body.Description = &description
			}
			fields := body.DisplayName != nil || body.Slug != nil || body.Description != nil
			if !fields && lifecycle == "" {
				return errors.New("give --name, --slug, --description, or --lifecycle to change")
			}

			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			var changed apiclient.ChannelSnapshot
			if fields {
				resp, err := c.UpdateChannelWithResponse(cmd.Context(), args[0], body)
				if err != nil {
					return err
				}
				if err := client.Check(resp, resp.JSON200 != nil); err != nil {
					return err
				}
				changed = resp.JSON200.Data
			}
			if lifecycle != "" {
				resp, err := c.SetChannelLifecycleWithResponse(cmd.Context(), args[0],
					apiclient.SetChannelLifecycleJSONRequestBody{LifecycleId: lifecycle})
				if err != nil {
					return err
				}
				if err := client.Check(resp, resp.JSON200 != nil); err != nil {
					return err
				}
				changed = resp.JSON200.Data
			}
			return printChannel(a, cmd, c, changed)
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&name, "name", "", "New display name")
	fl.StringVar(&slug, "slug", "", "New slug")
	fl.StringVar(&description, "description", "", "New description; empty removes it")
	fl.StringVar(&lifecycle, "lifecycle", "", "The ID of the Lifecycle its Releases follow from now on")
	return cmd
}
