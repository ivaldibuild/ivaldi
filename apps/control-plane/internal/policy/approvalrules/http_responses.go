package approvalrules

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/policy"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type ApprovalRuleResponse struct {
	Body api.Response[policy.ApprovalRuleSnapshot]
}

type ApprovalRuleListResponse struct {
	Body api.Response[pagination.Result[policy.ApprovalRuleSnapshot]]
}

func approvalRuleResponse(r *policy.ApprovalRule) *ApprovalRuleResponse {
	return &ApprovalRuleResponse{Body: api.SuccessResponse(nil, r.Snapshot())}
}

func approvalRuleListResponse(page *pagination.Result[*policy.ApprovalRule]) *ApprovalRuleListResponse {
	items := make([]policy.ApprovalRuleSnapshot, len(page.Items))
	for i, r := range page.Items {
		items[i] = r.Snapshot()
	}
	out := pagination.NewResult(items, page.TotalCount, page.HasNext, page.HasPrevious, page.NextCursor, page.PreviousCursor)
	return &ApprovalRuleListResponse{Body: api.SuccessResponse(nil, *out)}
}
