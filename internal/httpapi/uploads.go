package httpapi

import (
	"context"
	"errors"
	"io"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/workflow"
)

// saveUpload keeps the image in the body, as its bytes, for the session's
// agent to read.
func (srv *Server) saveUpload(ctx context.Context, r *http.Request) (any, error) {
	data, err := io.ReadAll(http.MaxBytesReader(nil, r.Body, workflow.MaxUploadBytes))
	var tooBig *http.MaxBytesError
	if errors.As(err, &tooBig) {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "the image is over 20 MB; an upload is at most 20 MB"}
	}
	if err != nil {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "read the upload: " + err.Error()}
	}
	return srv.flow.SaveUpload(ctx, r.PathValue("id"), data)
}
