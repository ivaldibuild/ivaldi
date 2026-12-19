package channel

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

func setDefaultCommand(a *app.App) *cobra.Command {
	cmd := channelCommand(a, "set-default CHANNEL", "Make a Channel its Application's default, by its ID",
		func(c *apiclient.ClientWithResponses, ctx context.Context, id string) (client.Response, *apiclient.ResponseChannelSnapshot, error) {
			resp, err := c.SetDefaultChannelWithResponse(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			return resp, resp.JSON200, nil
		})
	cmd.Long = "Make a Channel its Application's default in place of the one that was. Releases\n" +
		"the runtime agent observes on a Target with nothing current join the default, and\n" +
		"the default cannot be archived."
	return cmd
}
