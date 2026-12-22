package workitem

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
)

func criterionCommand(a *app.App) *cobra.Command {
	cmd := &cobra.Command{Use: "criterion", Short: "Manage a Work Item's acceptance criteria"}
	var description, updated, kind, reference string
	var position int64
	add := &cobra.Command{
		Use:   "add WORK_ITEM_ID",
		Short: "Append an acceptance criterion",
		Args:  cobra.ExactArgs(1),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			r, err := c.AddWorkItemCriterionWithResponse(cmd.Context(), args[0], apiclient.WorkItemCriterionBody{Description: description})
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	add.Flags().StringVar(&description, "description", "", "What must be true (required)")
	_ = add.MarkFlagRequired("description")

	update := &cobra.Command{
		Use:   "update WORK_ITEM_ID CRITERION_ID",
		Short: "Edit a criterion or move it to a new position",
		Args:  cobra.ExactArgs(2),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			if cmd.Flags().Changed("position") {
				if position < 0 {
					return errors.New("--position must be zero or greater")
				}
				r, err := c.MoveWorkItemCriterionWithResponse(cmd.Context(), args[0], args[1], apiclient.MoveWorkItemCriterionJSONRequestBody{Position: position})
				if err != nil {
					return err
				}
				return printItem(a, cmd, r, r.JSON200)
			}
			r, err := c.UpdateWorkItemCriterionWithResponse(cmd.Context(), args[0], args[1], apiclient.WorkItemCriterionBody{Description: updated})
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	update.Flags().StringVar(&updated, "description", "", "Revised criterion")
	update.Flags().Int64Var(&position, "position", 0, "New position, starting at zero")
	update.MarkFlagsOneRequired("description", "position")
	update.MarkFlagsMutuallyExclusive("description", "position")
	remove := &cobra.Command{
		Use:   "remove WORK_ITEM_ID CRITERION_ID",
		Short: "Remove a criterion",
		Args:  cobra.ExactArgs(2),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			r, err := c.RemoveWorkItemCriterionWithResponse(cmd.Context(), args[0], args[1])
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	var clear bool
	meet := &cobra.Command{
		Use:   "meet WORK_ITEM_ID CRITERION_ID",
		Short: "Record evidence or use --clear to mark a criterion unmet",
		Args:  cobra.ExactArgs(2),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			if clear {
				r, err := c.MarkWorkItemCriterionUnmetWithResponse(cmd.Context(), args[0], args[1])
				if err != nil {
					return err
				}
				return printItem(a, cmd, r, r.JSON200)
			}
			body := apiclient.MarkWorkItemCriterionMetJSONRequestBody{
				Kind:      apiclient.MarkWorkItemCriterionMetRequestBodyKind(kind),
				Reference: strings.TrimSpace(reference),
			}
			if !body.Kind.Valid() {
				return errors.New("--kind must be check, commit, pull_request, or note")
			}
			if body.Reference == "" {
				return errors.New("give --reference for the evidence or --clear")
			}
			r, err := c.MarkWorkItemCriterionMetWithResponse(cmd.Context(), args[0], args[1], body)
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	meet.Flags().StringVar(&kind, "kind", "note", "Evidence kind: check, commit, pull_request, or note")
	meet.Flags().StringVar(&reference, "reference", "", "Evidence reference or note")
	meet.Flags().BoolVar(&clear, "clear", false, "Mark unmet and remove the evidence")
	meet.MarkFlagsMutuallyExclusive("reference", "clear")
	meet.MarkFlagsMutuallyExclusive("kind", "clear")
	cmd.AddCommand(add, update, remove, meet)
	return cmd
}
