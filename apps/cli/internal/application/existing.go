package application

import (
	"context"
	"fmt"
	"strings"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

// existingApplication returns the active Application with the slug in the
// Project, with its default Channel, or nil when there is none.
func existingApplication(ctx context.Context, c *apiclient.ClientWithResponses, project, slug string) (*apiclient.CreatedApplication, error) {
	params := &apiclient.ListApplicationsParams{Limit: new(int64(100)), SortBy: new("slug")}
	for {
		resp, err := c.ListApplicationsWithResponse(ctx, project, params)
		if err != nil {
			return nil, err
		}
		if err := client.Check(resp, resp.JSON200 != nil); err != nil {
			return nil, err
		}
		page := resp.JSON200.Data
		for _, app := range page.Items {
			if app.Slug == slug {
				return withDefaultChannel(ctx, c, app)
			}
		}
		if !page.HasNext || page.NextCursor == nil {
			return nil, nil
		}
		params.NextCursor = page.NextCursor
	}
}

func withDefaultChannel(ctx context.Context, c *apiclient.ClientWithResponses, app apiclient.ApplicationSnapshot) (*apiclient.CreatedApplication, error) {
	resp, err := c.ListChannelsWithResponse(ctx, app.Id, nil)
	if err != nil {
		return nil, err
	}
	if err := client.Check(resp, resp.JSON200 != nil); err != nil {
		return nil, err
	}
	for _, ch := range resp.JSON200.Data {
		if ch.IsDefault {
			return &apiclient.CreatedApplication{Application: app, DefaultChannel: ch}, nil
		}
	}
	return nil, fmt.Errorf("application %s has no default Channel", app.Id)
}

// wanted is what application create asks for, to compare with an
// Application that already exists. Empty fields were not asked for.
type wanted struct {
	name, team, source, lifecycle string
}

// differences says how an existing Application differs from what was asked
// for, or returns "" when it matches.
func (w wanted) differences(existing apiclient.CreatedApplication) string {
	app := existing.Application
	var out []string
	if app.DisplayName != w.name {
		out = append(out, fmt.Sprintf("its name is %q, not %q", app.DisplayName, w.name))
	}
	if w.team != "" && app.OwnerTeamId != w.team {
		out = append(out, fmt.Sprintf("it is owned by Team %s, not %s", app.OwnerTeamId, w.team))
	}
	if w.source != "" {
		switch {
		case app.SourceId == nil || *app.SourceId == "":
			out = append(out, fmt.Sprintf("it is built from no Source, not %s", w.source))
		case *app.SourceId != w.source:
			out = append(out, fmt.Sprintf("it is built from Source %s, not %s", *app.SourceId, w.source))
		}
	}
	if w.lifecycle != "" && existing.DefaultChannel.LifecycleId != w.lifecycle {
		out = append(out, fmt.Sprintf("its default Channel follows Lifecycle %s, not %s", existing.DefaultChannel.LifecycleId, w.lifecycle))
	}
	return strings.Join(out, "; ")
}
