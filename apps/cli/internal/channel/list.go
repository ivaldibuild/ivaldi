package channel

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"

	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

func listCommand(a *app.App) *cobra.Command {
	var application string
	var all bool
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List an Application's Channels",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, err := c.ListChannelsWithResponse(cmd.Context(), application,
				&apiclient.ListChannelsParams{IncludeArchived: optional.Of(all)})
			if err != nil {
				return err
			}
			if err := client.Check(resp, resp.JSON200 != nil); err != nil {
				return err
			}
			channels := resp.JSON200.Data
			return a.Print(cmd, channels, func(w io.Writer) {
				for _, ch := range channels {
					var notes string
					if ch.IsDefault {
						notes = " (default)"
					}
					if ch.ArchivedAt != nil {
						notes = " (archived)"
					}
					fmt.Fprintf(w, "%-32s %-24s %s%s, %s\n", ch.Id, ch.Slug, ch.DisplayName, notes, rulesCount(len(ch.Rules)))
				}
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&application, "application", "", "The Application's ID or slug (required)")
	fl.BoolVar(&all, "all", false, "Include archived Channels")
	_ = cmd.MarkFlagRequired("application")
	return cmd
}

func rulesCount(n int) string {
	switch n {
	case 0:
		return "admits every Release"
	case 1:
		return "1 rule"
	}
	return fmt.Sprintf("%d rules", n)
}
