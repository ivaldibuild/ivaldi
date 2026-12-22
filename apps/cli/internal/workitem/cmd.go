// Package workitem manages a Project's Work Items and acceptance criteria.
package workitem

import (
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

func New(a *app.App) *cobra.Command {
	cmd := &cobra.Command{
		Use: "work-item", Short: "Manage a Project's Work Items and acceptance criteria",
		Example: `  ivaldictl work-item create --project PROJECT_ID --title "Add search" --criterion "Find an item by name"
  ivaldictl work-item list --project PROJECT_ID --status open -o text
  ivaldictl work-item get 42 --project PROJECT_ID
  ivaldictl work-item assign WORK_ITEM_ID PRINCIPAL_ID
  ivaldictl work-item status WORK_ITEM_ID blocked --reason "Waiting for design review"
  ivaldictl work-item criterion meet WORK_ITEM_ID CRITERION_ID --kind check --reference CHECK_ID`,
	}
	cmd.AddCommand(createCommand(a), listCommand(a), getCommand(a), updateCommand(a), statusCommand(a), assignCommand(a), criterionCommand(a))
	cmd.AddCommand(
		&cobra.Command{
			Use:   "archive WORK_ITEM_ID",
			Short: "Archive a Work Item",
			Args:  cobra.ExactArgs(1),
			RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
				r, err := c.ArchiveWorkItemWithResponse(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return printItem(a, cmd, r, r.JSON200)
			}),
		},
		&cobra.Command{
			Use:   "restore WORK_ITEM_ID",
			Short: "Restore an archived Work Item",
			Args:  cobra.ExactArgs(1),
			RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
				r, err := c.RestoreWorkItemWithResponse(cmd.Context(), args[0])
				if err != nil {
					return err
				}
				return printItem(a, cmd, r, r.JSON200)
			}),
		},
	)
	return cmd
}

func run(a *app.App, call func(*cobra.Command, []string, *apiclient.ClientWithResponses) error) func(*cobra.Command, []string) error {
	return func(cmd *cobra.Command, args []string) error {
		c, err := a.Client(cmd)
		if err != nil {
			return err
		}
		return call(cmd, args, c)
	}
}

func printItem(a *app.App, cmd *cobra.Command, r client.Response, data *apiclient.ResponseWorkItemSnapshot) error {
	if err := client.Check(r, data != nil); err != nil {
		return err
	}
	item := data.Data
	return a.Print(cmd, item, func(w io.Writer) {
		printSummary(w, item)
		fmt.Fprintf(w, "%s · %s priority · team %s · assignee %s\n", item.Kind, item.Priority, item.OwnerTeamId, optional.Or(item.AssigneePrincipalId, "unassigned"))
		if item.BlockedReason != nil {
			fmt.Fprintln(w, "Blocked:", *item.BlockedReason)
		}
		if len(item.Labels) > 0 {
			fmt.Fprintln(w, "Labels:", strings.Join(item.Labels, ", "))
		}
		if item.Description != "" {
			fmt.Fprintln(w, item.Description)
		}
		for _, criterion := range item.AcceptanceCriteria {
			mark := " "
			if criterion.Met {
				mark = "x"
			}
			fmt.Fprintf(w, "[%s] %s  %s\n", mark, criterion.Id, criterion.Description)
			if e := criterion.Evidence; e != nil {
				fmt.Fprintf(w, "    %s: %s\n", e.Kind, e.Reference)
			}
		}
	})
}

func printSummary(w io.Writer, item apiclient.WorkItemSnapshot) {
	state := string(item.Status)
	if item.ArchivedAt != nil {
		state += " (archived)"
	}
	fmt.Fprintf(w, "#%d  %s  %s  %s\n", item.Number, item.Id, state, item.Title)
}

func getCommand(a *app.App) *cobra.Command {
	var project string
	cmd := &cobra.Command{
		Use:   "get WORK_ITEM_ID | NUMBER --project PROJECT_ID",
		Short: "Get a Work Item by ID or Project number",
		Args:  cobra.ExactArgs(1),
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			if project != "" {
				number, err := strconv.ParseInt(args[0], 10, 64)
				if err != nil || number < 1 {
					return errors.New("give a positive Work Item number with --project")
				}
				r, err := c.GetWorkItemByNumberWithResponse(cmd.Context(), project, number)
				if err != nil {
					return err
				}
				return printItem(a, cmd, r, r.JSON200)
			}
			r, err := c.GetWorkItemWithResponse(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			return printItem(a, cmd, r, r.JSON200)
		}),
	}
	cmd.Flags().StringVar(&project, "project", "", "Look up a number in this Project")
	return cmd
}

const statuses = "open, ready, in_progress, in_review, blocked, done, cancelled"

func listCommand(a *app.App) *cobra.Command {
	var project, team, assignee, status, cursor string
	var all bool
	var limit int64
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List a Project's Work Items",
		Args:  cobra.NoArgs,
		RunE: run(a, func(cmd *cobra.Command, args []string, c *apiclient.ClientWithResponses) error {
			params := &apiclient.ListWorkItemsParams{
				OwnerTeamId:         optional.Of(team),
				AssigneePrincipalId: optional.Of(assignee),
				IncludeArchived:     optional.Of(all),
				Limit:               &limit,
				NextCursor:          optional.Of(cursor),
				Status:              optional.Of(apiclient.ListWorkItemsParamsStatus(status)),
			}
			if params.Status != nil && !params.Status.Valid() {
				return fmt.Errorf("--status must be one of %s", statuses)
			}
			if limit < 1 || limit > 100 {
				return errors.New("--limit must be between 1 and 100")
			}
			r, err := c.ListWorkItemsWithResponse(cmd.Context(), project, params)
			if err != nil {
				return err
			}
			if err := client.Check(r, r.JSON200 != nil); err != nil {
				return err
			}
			page := r.JSON200.Data
			return a.Print(cmd, page, func(w io.Writer) {
				for _, item := range page.Items {
					printSummary(w, item)
				}
				fmt.Fprintf(w, "%d of %d\n", len(page.Items), page.TotalCount)
				if page.HasNext && page.NextCursor != nil {
					fmt.Fprintln(w, "Next page: --cursor", *page.NextCursor)
				}
			})
		}),
	}
	f := cmd.Flags()
	f.StringVar(&project, "project", "", "Project ID (required)")
	f.StringVar(&team, "team", "", "Filter by owning Team ID")
	f.StringVar(&assignee, "assignee", "", "Filter by user or Agent principal ID")
	f.StringVar(&status, "status", "", "Filter by status: "+statuses)
	f.BoolVar(&all, "all", false, "Include archived Work Items")
	f.Int64Var(&limit, "limit", 20, "Most Work Items to show (1–100)")
	f.StringVar(&cursor, "cursor", "", "Continue from the previous page's next_cursor")
	_ = cmd.MarkFlagRequired("project")
	return cmd
}
