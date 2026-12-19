package channel

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

func restoreCommand(a *app.App) *cobra.Command {
	return channelCommand(a, "restore CHANNEL", "Restore an archived Channel, by its ID",
		func(c *apiclient.ClientWithResponses, ctx context.Context, id string) (client.Response, *apiclient.ResponseChannelSnapshot, error) {
			resp, err := c.RestoreChannelWithResponse(ctx, id)
			if err != nil {
				return nil, nil, err
			}
			return resp, resp.JSON200, nil
		})
}
