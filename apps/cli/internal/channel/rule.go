package channel

import (
	"context"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
)

func ruleCommand(a *app.App) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "rule",
		Short: "Add, replace, and remove a Channel's rules",
		Long: "Change a Channel's rules one at a time. A Release joins the Channel only when it\n" +
			"meets every rule. ivaldictl channel get lists them with their IDs.",
	}
	cmd.AddCommand(ruleAddCommand(a), ruleUpdateCommand(a), ruleRemoveCommand(a))
	return cmd
}

const ruleFlagsHelp = "The rule comes from --version (with --pre-release or --stable) or\n" +
	"--version-pattern for a version rule, or --git-ref for a git_ref rule, checking\n" +
	"--artifact's Build when it is given."

func ruleAddCommand(a *app.App) *cobra.Command {
	var rules ruleFlags
	cmd := &cobra.Command{
		Use:     "add CHANNEL",
		Short:   "Add a rule to a Channel",
		Long:    "Add a rule to a Channel, by its ID.\n\n" + ruleFlagsHelp,
		Example: "  ivaldictl channel rule add chn_01J... --version 2.0 --stable --artifact api",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeRule(a, cmd, args[0], &rules,
				func(c *apiclient.ClientWithResponses, ctx context.Context, rule apiclient.RuleBody) (client.Response, *apiclient.ResponseChannelSnapshot, error) {
					resp, err := c.AddChannelRuleWithResponse(ctx, args[0], rule)
					if err != nil {
						return nil, nil, err
					}
					return resp, resp.JSON200, nil
				})
		},
	}
	rules.register(cmd.Flags())
	return cmd
}

func ruleUpdateCommand(a *app.App) *cobra.Command {
	var rules ruleFlags
	cmd := &cobra.Command{
		Use:   "update CHANNEL RULE",
		Short: "Replace one of a Channel's rules",
		Long:  "Replace a Channel's rule, by their IDs, with the one the flags give.\n\n" + ruleFlagsHelp,
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			return changeRule(a, cmd, args[0], &rules,
				func(c *apiclient.ClientWithResponses, ctx context.Context, rule apiclient.RuleBody) (client.Response, *apiclient.ResponseChannelSnapshot, error) {
					resp, err := c.UpdateChannelRuleWithResponse(ctx, args[0], args[1], rule)
					if err != nil {
						return nil, nil, err
					}
					return resp, resp.JSON200, nil
				})
		},
	}
	rules.register(cmd.Flags())
	return cmd
}

func ruleRemoveCommand(a *app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "remove CHANNEL RULE",
		Short: "Remove one of a Channel's rules, by their IDs",
		Args:  cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, err := c.RemoveChannelRuleWithResponse(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			if err := client.Check(resp, resp.JSON200 != nil); err != nil {
				return err
			}
			return printChannel(a, cmd, c, resp.JSON200.Data)
		},
	}
}

// changeRule sends the one rule the flags write, its artifact looked up in the
// Channel's Application, and prints the Channel.
func changeRule(a *app.App, cmd *cobra.Command, channelID string, rules *ruleFlags,
	send func(*apiclient.ClientWithResponses, context.Context, apiclient.RuleBody) (client.Response, *apiclient.ResponseChannelSnapshot, error),
) error {
	rule, err := rules.one()
	if err != nil {
		return err
	}
	c, err := a.Client(cmd)
	if err != nil {
		return err
	}
	if rules.artifact != "" {
		got, err := c.GetChannelWithResponse(cmd.Context(), channelID)
		if err != nil {
			return err
		}
		if err := client.Check(got, got.JSON200 != nil); err != nil {
			return err
		}
		scoped := []apiclient.RuleBody{rule}
		if err := rules.scope(cmd.Context(), c, got.JSON200.Data.ApplicationId, scoped); err != nil {
			return err
		}
		rule = scoped[0]
	}
	resp, data, err := send(c, cmd.Context(), rule)
	if err != nil {
		return err
	}
	if err := client.Check(resp, data != nil); err != nil {
		return err
	}
	return printChannel(a, cmd, c, data.Data)
}
