package pools

import (
	"github.com/ivaldibuild/ivaldi-control-plane/internal/api"
	"github.com/ivaldibuild/ivaldi-control-plane/internal/runner"
	"github.com/ivaldibuild/ivaldi/pkg/pagination"
)

type WorkerPoolResponse struct {
	Body api.Response[runner.WorkerPoolSnapshot]
}

type WorkerPoolListResponse struct {
	Body api.Response[pagination.Result[runner.WorkerPoolSnapshot]]
}

type WorkerListResponse struct {
	Body api.Response[[]runner.Worker]
}

type ModelListResponse struct {
	Body api.Response[[]runner.CredentialModels]
}

func poolResponse(c *runner.WorkerPool) *WorkerPoolResponse {
	return &WorkerPoolResponse{Body: api.SuccessResponse(nil, c.Snapshot())}
}

// snapshots maps a page of domain objects to their snapshots.
func snapshots[T any, S any](r *pagination.Result[T], snapshot func(T) S) pagination.Result[S] {
	items := make([]S, 0, len(r.Items))
	for _, it := range r.Items {
		items = append(items, snapshot(it))
	}
	return pagination.Result[S]{
		Items:          items,
		TotalCount:     r.TotalCount,
		HasNext:        r.HasNext,
		HasPrevious:    r.HasPrevious,
		NextCursor:     r.NextCursor,
		PreviousCursor: r.PreviousCursor,
	}
}
