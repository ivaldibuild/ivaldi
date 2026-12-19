// Package grant grants roles on resources and lists and removes grants.
package grant

import (
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/ivaldibuild/ivaldi-cli/internal/apiclient"
	"github.com/ivaldibuild/ivaldi-cli/internal/app"
	"github.com/ivaldibuild/ivaldi-cli/internal/client"
	"github.com/ivaldibuild/ivaldi-cli/internal/expiry"

	"github.com/ivaldibuild/ivaldi/pkg/optional"
)

func New(a *app.App) *cobra.Command {
	cmd := &cobra.Command{
		Use:     "grant",
		Aliases: []string{"grants"},
		Short:   "Grant roles on resources, and list and remove grants",
		Long: "Grant a role on a resource, such as the Organization, a Workspace, or a Project, to\n" +
			"a principal (a user, Agent, or service account), a group, or a Team. A role on a\n" +
			"resource applies to everything beneath it. The roles are owner (only on the\n" +
			"Organization), admin (on the Organization or a Workspace), member, and viewer.",
	}
	cmd.AddCommand(createCommand(a), listCommand(a), removeCommand(a))
	return cmd
}

type createFlags struct {
	role, resource, principal, group, team string
	expires                                expiry.Flags
}

func createCommand(a *app.App) *cobra.Command {
	var f createFlags
	cmd := &cobra.Command{
		Use:   "create",
		Short: "Grant a role on a resource to a principal, a group, or a Team",
		Long: "Grant a role on a resource. Granting needs grant.manage on the resource, and\n" +
			"granting owner needs owner.manage, which only owners hold.",
		Example: "  # Let a CI service account create and publish Releases in a Workspace\n" +
			"  ivaldictl grant create --role admin --resource wsp_01J... --principal prn_01J...\n\n" +
			"  # Give a Team read access to a Project for 30 days\n" +
			"  ivaldictl grant create --role viewer --resource prj_01J... --team team_01J... --expires-in 30d",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			body, err := f.body(a.Now())
			if err != nil {
				return err
			}
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, err := c.CreateGrantWithResponse(cmd.Context(), body)
			if err != nil {
				return err
			}
			if err := client.Check(resp, resp.JSON201 != nil); err != nil {
				return err
			}
			g := resp.JSON201.Data
			return a.Print(cmd, g, func(w io.Writer) {
				fmt.Fprintf(w, "Granted %s on %s to %s (%s), %s.\n", g.Role, g.ResourceId, grantee(g), g.Id, status(g))
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&f.role, "role", "", "The role: owner, admin, member, or viewer (required)")
	fl.StringVar(&f.resource, "resource", "", "The ID of the resource it is granted on, such as a Workspace's (required)")
	fl.StringVar(&f.principal, "principal", "", "The ID of the user, Agent, or service account to grant it to")
	fl.StringVar(&f.group, "group", "", "The ID of the group to grant it to")
	fl.StringVar(&f.team, "team", "", "The ID of the Team to grant it to; its members hold it while they are members")
	f.expires.Register(cmd, "the grant stops applying")
	_ = cmd.MarkFlagRequired("role")
	_ = cmd.MarkFlagRequired("resource")
	cmd.MarkFlagsOneRequired("principal", "group", "team")
	cmd.MarkFlagsMutuallyExclusive("principal", "group", "team")
	return cmd
}

func (f createFlags) body(now time.Time) (apiclient.CreateGrantJSONRequestBody, error) {
	role := apiclient.CreateGrantRequestBodyRole(f.role)
	if !role.Valid() {
		return apiclient.CreateGrantJSONRequestBody{}, fmt.Errorf("--role %q must be owner, admin, member, or viewer", f.role)
	}
	expires, err := f.expires.Time(now)
	if err != nil {
		return apiclient.CreateGrantJSONRequestBody{}, err
	}
	if expires != nil && !expires.After(now) {
		return apiclient.CreateGrantJSONRequestBody{}, errors.New("--expires-at must be in the future")
	}
	return apiclient.CreateGrantJSONRequestBody{
		Role:        role,
		ResourceId:  f.resource,
		PrincipalId: optional.Of(f.principal),
		GroupId:     optional.Of(f.group),
		TeamId:      optional.Of(f.team),
		ExpiresAt:   expires,
	}, nil
}

func listCommand(a *app.App) *cobra.Command {
	var resource, sortOrder string
	var inherited, expired bool
	var limit int64
	cmd := &cobra.Command{
		Use:   "list",
		Short: "List the roles granted on a resource",
		Long: "List the grants on a resource. With --inherited, the grants on the resources above\n" +
			"it are listed too, since they apply to it as well; text output marks them.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			order := apiclient.ListGrantsParamsSortOrder(sortOrder)
			if sortOrder != "" && !order.Valid() {
				return fmt.Errorf("--order %q must be asc or desc", sortOrder)
			}
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, err := c.ListGrantsWithResponse(cmd.Context(), &apiclient.ListGrantsParams{
				ResourceId:       resource,
				IncludeAncestors: optional.Of(inherited),
				IncludeExpired:   optional.Of(expired),
				Limit:            &limit,
				SortOrder:        optional.Of(order),
			})
			if err != nil {
				return err
			}
			if err := client.Check(resp, resp.JSON200 != nil); err != nil {
				return err
			}
			page := resp.JSON200.Data
			return a.Print(cmd, page, func(w io.Writer) {
				for _, g := range page.Items {
					on := ""
					if g.ResourceId != resource {
						on = " (from " + g.ResourceId + ")"
					}
					fmt.Fprintf(w, "%-32s %-8s %s%s, %s\n", g.Id, roleName(g), grantee(g), on, status(g))
				}
				fmt.Fprintf(w, "%d of %d\n", len(page.Items), page.TotalCount)
			})
		},
	}
	fl := cmd.Flags()
	fl.StringVar(&resource, "resource", "", "The resource's ID, such as the Organization's or a Workspace's (required)")
	fl.BoolVar(&inherited, "inherited", false, "Also list the grants on the resources above it, which apply to it too")
	fl.BoolVar(&expired, "expired", false, "Also list grants that have expired")
	fl.Int64Var(&limit, "limit", 50, "Most grants to show, up to 100")
	fl.StringVar(&sortOrder, "order", "", "Sort direction by when they were made: asc or desc")
	_ = cmd.MarkFlagRequired("resource")
	return cmd
}

func removeCommand(a *app.App) *cobra.Command {
	return &cobra.Command{
		Use:   "remove GRANT",
		Short: "Remove a grant, by its ID",
		Long: "Remove a grant. ivaldictl grant list shows their IDs. Removing the owner grant of\n" +
			"the Organization's last active owner is refused.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c, err := a.Client(cmd)
			if err != nil {
				return err
			}
			resp, err := c.RemoveGrantWithResponse(cmd.Context(), args[0])
			if err != nil {
				return err
			}
			if err := client.Check(resp, true); err != nil {
				return err
			}
			removed := map[string]any{"id": args[0], "removed": true}
			return a.Print(cmd, removed, func(w io.Writer) {
				fmt.Fprintf(w, "Grant %s is removed.\n", args[0])
			})
		},
	}
}

// grantee says who holds a grant, such as "service_account GitHub Actions
// (prn_1)" or "Team team_1".
func grantee(g apiclient.Grant) string {
	switch {
	case g.Principal != nil:
		return fmt.Sprintf("%s %s (%s)", g.Principal.Kind, g.Principal.DisplayName, g.Principal.Id)
	case g.Group != nil && g.Group.TeamId != nil:
		return "Team " + *g.Group.TeamId
	case g.Group != nil:
		return fmt.Sprintf("group %s (%s)", g.Group.Name, g.Group.Id)
	}
	return "nobody"
}

// roleName is the built-in role's key, or the custom role's ID.
func roleName(g apiclient.Grant) string {
	if g.Role != "" {
		return g.Role
	}
	return g.RoleId
}

// status says until when a grant applies.
func status(g apiclient.Grant) string {
	if g.ExpiresAt != nil {
		return "expires " + g.ExpiresAt.UTC().Format(time.RFC3339)
	}
	return "never expires"
}
