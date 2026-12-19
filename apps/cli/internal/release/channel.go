package release

import (
	"context"
	"fmt"
	"strings"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

// channelPrefix starts every Channel ID. Slugs are lowercase letters, digits,
// and hyphens, so a value starting with it is never a slug.
const channelPrefix = "chn_"

// channelID returns the ID of the Channel --channel names: an ID as it is, or
// the ID of the Application's Channel with that slug, looked up among its
// active Channels, or with includeArchived among archived ones too, an active
// one first.
func channelID(ctx context.Context, c *apiclient.ClientWithResponses, application, value string, includeArchived bool) (string, error) {
	if value == "" || strings.HasPrefix(value, channelPrefix) {
		return value, nil
	}
	params := &apiclient.ListChannelsParams{}
	if includeArchived {
		params.IncludeArchived = &includeArchived
	}
	resp, err := c.ListChannelsWithResponse(ctx, application, params)
	if err != nil {
		return "", err
	}
	if err := client.Check(resp, resp.JSON200 != nil); err != nil {
		return "", fmt.Errorf("look up Channel %q: %w", value, err)
	}
	var archived string
	for _, ch := range resp.JSON200.Data {
		if ch.Slug != value {
			continue
		}
		if ch.ArchivedAt == nil {
			return ch.Id, nil
		}
		archived = ch.Id
	}
	if archived != "" {
		return archived, nil
	}
	which := "active Channel"
	if includeArchived {
		which = "Channel"
	}
	return "", fmt.Errorf("application %s has no %s %q; ivaldictl channel list --application %s shows them", application, which, value, application)
}
