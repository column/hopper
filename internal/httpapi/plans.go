package httpapi

import (
	"context"
	"net/http"

	"github.com/column/hopper/internal/api"
)

// planLooked is the plan page saying it showed Ben the snapshot at seq.
func (srv *Server) planLooked(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Seq *int64 `json:"seq"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.Seq == nil || *body.Seq < 0 {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "invalid request body: seq must be a sequence of at least 0"}
	}
	id := r.PathValue("id")
	moved, err := srv.store.MarkPlanLooked(ctx, id, *body.Seq)
	if err != nil {
		return nil, err
	}
	return struct {
		Moved bool `json:"moved"`
	}{moved}, nil
}
