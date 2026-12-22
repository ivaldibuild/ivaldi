package workitem

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

type details struct {
	title, description, kind, priority, team string
	labels                                   []string
}

func (d *details) flags(cmd *cobra.Command) {
	f := cmd.Flags()
	f.StringVar(&d.title, "title", "", "Work Item title")
	f.StringVar(&d.description, "description", "", "What the work involves")
	f.StringVar(&d.kind, "kind", "", "task, bug, feature, chore, or incident")
	f.StringVar(&d.priority, "priority", "", "none, low, medium, high, or urgent")
	f.StringVar(&d.team, "team", "", "Owning Team ID")
	f.StringArrayVar(&d.labels, "label", nil, "Label (repeat for each label)")
}

func (d details) validate(cmd *cobra.Command) error {
	f := cmd.Flags()
	if f.Changed("title") && strings.TrimSpace(d.title) == "" {
		return errors.New("--title must not be empty")
	}
	if f.Changed("team") && strings.TrimSpace(d.team) == "" {
		return errors.New("--team must not be empty")
	}
	if f.Changed("kind") && !apiclient.WorkItemSnapshotKind(d.kind).Valid() {
		return fmt.Errorf("unknown --kind %q", d.kind)
	}
	if f.Changed("priority") && !apiclient.WorkItemSnapshotPriority(d.priority).Valid() {
		return fmt.Errorf("unknown --priority %q", d.priority)
	}
	return nil
}

func createCommand(a *app.App) *cobra.Command {
	var d details
	var project, assignee string
	var criteria []string
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Create a Work Item in a Project",
		Args:  cobra.NoArgs,
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			if err := d.validate(cmd); err != nil {
				return err
			}
			body := apiclient.CreateWorkItemJSONRequestBody{
				Title:               d.title,
				Description:         optional.Of(d.description),
				OwnerTeamId:         optional.Of(d.team),
				Kind:                optional.Of(apiclient.CreateWorkItemRequestBodyKind(d.kind)),
				Priority:            optional.Of(apiclient.CreateWorkItemRequestBodyPriority(d.priority)),
				AssigneePrincipalId: optional.Of(assignee),
			}
			if len(d.labels) > 0 {
				body.Labels = &d.labels
			}
			if len(criteria) > 0 {
				body.AcceptanceCriteria = &criteria
			}
			r, err := c.CreateWorkItemWithResponse(cmd.Context(), project, body)
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON201)
		}),
	}
	d.flags(cmd)
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "Project ID (required)")
	f.StringVar(&assignee, "assignee", "", "User or Agent principal ID")
	f.StringArrayVar(&criteria, "criterion", nil, "Acceptance criterion (repeat for each criterion)")
	_ = cmd.MarkFlagRequired("project")
	_ = cmd.MarkFlagRequired("title")
	return cmd
}

func updateCommand(a *app.App) *cobra.Command {
	var d details
	var clear bool
	cmd := &cobra.Command{
		Use:   "update WORK_ITEM_ID",
		Short: "Edit a Work Item's details or replace its labels",
		Args:  cobra.ExactArgs(1),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			if err := d.validate(cmd); err != nil {
				return err
			}
			body := apiclient.UpdateWorkItemJSONRequestBody{
				Title:       optional.Of(d.title),
				OwnerTeamId: optional.Of(d.team),
				Kind:        optional.Of(apiclient.UpdateWorkItemRequestBodyKind(d.kind)),
				Priority:    optional.Of(apiclient.UpdateWorkItemRequestBodyPriority(d.priority)),
			}
			if cmd.Flags().Changed("description") {
				body.Description = &d.description
			}
			if clear {
				body.Labels = &[]string{}
			} else if len(d.labels) > 0 {
				body.Labels = &d.labels
			}
			if body == (apiclient.UpdateWorkItemJSONRequestBody{}) {
				return errors.New("give at least one field to change")
			}
			r, err := c.UpdateWorkItemWithResponse(cmd.Context(), args[0], body)
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	d.flags(cmd)
	cmd.Flags().BoolVar(&clear, "clear-labels", false, "Remove all labels")
	cmd.MarkFlagsMutuallyExclusive("label", "clear-labels")
	return cmd
}

func statusCommand(a *app.App) *cobra.Command {
	var reason string
	cmd := &cobra.Command{
		Use:   "status WORK_ITEM_ID STATUS",
		Short: "Change status to one of " + statuses,
		Args:  cobra.ExactArgs(2),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			body := apiclient.ChangeWorkItemStatusJSONRequestBody{
				Status:        apiclient.ChangeWorkItemStatusRequestBodyStatus(args[1]),
				BlockedReason: optional.Of(strings.TrimSpace(reason)),
			}
			if !body.Status.Valid() {
				return fmt.Errorf("status must be one of %s", statuses)
			}
			if body.Status == "blocked" && body.BlockedReason == nil {
				return errors.New("give --reason when blocking a Work Item")
			}
			if body.Status != "blocked" && body.BlockedReason != nil {
				return errors.New("--reason applies only to blocked Work Items")
			}
			r, err := c.ChangeWorkItemStatusWithResponse(cmd.Context(), args[0], body)
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	cmd.Flags().StringVar(&reason, "reason", "", "Why the Work Item is blocked")
	return cmd
}

func assignCommand(a *app.App) *cobra.Command {
	var clear bool
	cmd := &cobra.Command{
		Use:   "assign WORK_ITEM_ID [PRINCIPAL_ID]",
		Short: "Assign a user or Agent, or use --clear to unassign",
		Args:  cobra.RangeArgs(1, 2),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			if clear == (len(args) == 2) {
				return errors.New("give either a principal ID or --clear")
			}
			if clear {
				r, err := c.UnassignWorkItemWithResponse(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return printItem(a, cmd, r, r.JSON200)
			}
			r, err := c.AssignWorkItemWithResponse(cmd.Context(), args[0], apiclient.AssignWorkItemJSONRequestBody{AssigneePrincipalId: args[1]})
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	cmd.Flags().BoolVar(&clear, "clear", false, "Clear the assignee")
	return cmd
}
