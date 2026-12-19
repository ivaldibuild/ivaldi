// Package channel creates and manages an Application's Channels and their
// rules.
package channel

import (
	"context"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

func New(a *app.App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "channel",
		Short: "Create and manage an Application's Channels and their rules",
		Long: "Create and manage Channels. A Channel is one way an Application's Releases ship,\n" +
			"such as mainline or hotfix: its rules decide which Releases join it, and its\n" +
			"Lifecycle where they are deployed. A Release created without --channel joins the\n" +
			"one Channel whose rules it meets, so a Channel without rules, which admits every\n" +
			"Release, makes Releases that meet another Channel's rules name their Channel.",
	}

	cmd.AddCommand(
		createCommand(a),
		listCommand(a),
		getCommand(a),
		updateCommand(a),
		setDefaultCommand(a),
		archiveCommand(a),
		restoreCommand(a),
		ruleCommand(a),
	)

	return cmd
}

// channelCall is one call that returns a Channel, made with its ID.
type channelCall func(c *apiclient.ClientWithResponses, ctx context.Context, id string) (client.Response, *apiclient.ResponseChannelSnapshot, error)

// channelCommand builds a command that makes one call on one Channel and prints
// the Channel it returns.
func channelCommand(a *app.App, use, short string, call channelCall) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, data, err := call(c, cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := client.Check(resp, data != nil); err != nil {
				return err
			}
			return printChannel(a, cmd, c, data.Data)
		},
	}
}

// printChannel writes a Channel as JSON, or for -o text, a summary with its
// rules, naming the artifacts they check.
func printChannel(a *app.App, cmd *cobra.Command, c *apiclient.ClientWithResponses, ch apiclient.ChannelSnapshot) error {
	return a.Print(cmd, ch, func(w io.Writer) {
		status := "active"
		if ch.ArchivedAt != nil {
			status = "archived"
		}
		if ch.IsDefault {
			status += ", the default,"
		}
		fmt.Fprintf(w, "Channel %s (%s) is %s in Application %s, following Lifecycle %s.\n",
			ch.DisplayName, ch.Id, status, ch.ApplicationId, ch.LifecycleId)
		if len(ch.Rules) == 0 {
			fmt.Fprintln(w, "It has no rules, so it admits every Release.")
			return
		}
		names := map[string]string{}
		for _, r := range ch.Rules {
			if r.ArtifactId != nil {
				names = artifactNames(cmd.Context(), c, ch.ApplicationId)
				break
			}
		}
		fmt.Fprintln(w, "Releases join when:")
		for _, r := range ch.Rules {
			fmt.Fprintf(w, "  %-32s %s\n", r.Id, describe(r, names))
		}
	})
}
