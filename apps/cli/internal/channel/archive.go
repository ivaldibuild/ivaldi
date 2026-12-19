package channel

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

func archiveCommand(a *app.App) *cobra.Command {
	return channelCommand(a, "archive CHANNEL",
		"Archive a Channel that isn't the default and has no Variable values scoped to it, by its ID",
		func(c *apiclient.ClientWithResponses, ctx context.Context, id string) (client.Response, *apiclient.ResponseChannelSnapshot, error) {
			resp, err := c.ArchiveChannelWithResponse(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			return resp, resp.JSON200, nil
		})
}
