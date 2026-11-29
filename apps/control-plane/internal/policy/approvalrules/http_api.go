package approvalrules

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/identity"
)

// ApprovalRuleController serves the approval rule operations. Every
// operation requires an access token; the caller's Organization comes from
// the token, never from the request.
type ApprovalRuleController struct {
	service policy.ApprovalRuleService
}

var _ api.Routes = (*ApprovalRuleController)(nil)

func NewApprovalRuleController(service policy.ApprovalRuleService) *ApprovalRuleController {
	return &ApprovalRuleController{service: service}
}

var bearer = []map[string][]string{{api.BearerAuth: {}}}

func (c *ApprovalRuleController) RegisterRoutes(h huma.API) {
	register(h, "list-approval-rules", http.MethodGet, "/approval-rules", "List the approval rules in effect at an Organization or a Workspace", 0, c.ListApprovalRules)
	register(h, "create-approval-rule", http.MethodPost, "/approval-rules", "Create an approval rule", http.StatusCreated, c.CreateApprovalRule)
	register(h, "get-approval-rule", http.MethodGet, "/approval-rules/{approval_rule_id}", "Get an approval rule", 0, c.GetApprovalRule)
	register(h, "update-approval-rule", http.MethodPatch, "/approval-rules/{approval_rule_id}", "Change what an approval rule matches, or its reason", 0, c.UpdateApprovalRule)
	register(h, "archive-approval-rule", http.MethodPost, "/approval-rules/{approval_rule_id}/archive", "Archive an approval rule, so it stops matching", 0, c.ArchiveApprovalRule)
	register(h, "restore-approval-rule", http.MethodPost, "/approval-rules/{approval_rule_id}/restore", "Restore an archived approval rule", 0, c.RestoreApprovalRule)
}

func register[I, O any](h huma.API, id, method, path, summary string, status int, handler func(context.Context, *I) (*O, error)) {
	huma.Register(h, huma.Operation{
		OperationID:   id,
		Method:        method,
		Path:          path,
		Summary:       summary,
		Tags:          []string{"policy"},
		DefaultStatus: status,
		Security:      bearer,
	}, handler)
}

// caller returns the authenticated caller. The API refuses a secured
// operation without a valid token, so a missing caller is a wiring bug.
func caller(ctx context.Context) (identity.Caller, error) {
	c, ok := identity.CallerFrom(ctx)
	if !ok {
		return identity.Caller{}, huma.Error401Unauthorized("an access token is required")
	}
	return c, nil
}

func (c *ApprovalRuleController) ListApprovalRules(ctx context.Context, req *ListApprovalRulesRequest) (*ApprovalRuleListResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	page, err := c.service.ListApprovalRules(ctx, who.Actor, req.query(who.OrganizationID))
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return approvalRuleListResponse(page), nil
}

func (c *ApprovalRuleController) CreateApprovalRule(ctx context.Context, req *CreateApprovalRuleRequest) (*ApprovalRuleResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	r, err := c.service.CreateApprovalRule(ctx, who.Actor, req.input(who.OrganizationID))
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return approvalRuleResponse(r), nil
}

func (c *ApprovalRuleController) GetApprovalRule(ctx context.Context, req *ApprovalRuleIDRequest) (*ApprovalRuleResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	r, err := c.service.GetApprovalRule(ctx, who.Actor, who.OrganizationID, req.ApprovalRuleID)
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return approvalRuleResponse(r), nil
}

func (c *ApprovalRuleController) UpdateApprovalRule(ctx context.Context, req *UpdateApprovalRuleRequest) (*ApprovalRuleResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	r, err := c.service.UpdateApprovalRule(ctx, who.Actor, req.input(who.OrganizationID))
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return approvalRuleResponse(r), nil
}

func (c *ApprovalRuleController) ArchiveApprovalRule(ctx context.Context, req *ApprovalRuleIDRequest) (*ApprovalRuleResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	r, err := c.service.ArchiveApprovalRule(ctx, who.Actor, who.OrganizationID, req.ApprovalRuleID)
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return approvalRuleResponse(r), nil
}

func (c *ApprovalRuleController) RestoreApprovalRule(ctx context.Context, req *ApprovalRuleIDRequest) (*ApprovalRuleResponse, error) {
	who, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	r, err := c.service.RestoreApprovalRule(ctx, who.Actor, who.OrganizationID, req.ApprovalRuleID)
	if err != nil {
		return nil, httpError(ctx, err)
	}
	return approvalRuleResponse(r), nil
}
