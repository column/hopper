package httpapi

import (
	"context"
	"net/http"
)

func (srv *Server) wakeLater(ctx context.Context, r *http.Request) (any, error) {
	return srv.flow.WakeLater(ctx, r.PathValue("id"))
}

func (srv *Server) dropLater(ctx context.Context, r *http.Request) (any, error) {
	return srv.flow.DropLater(ctx, r.PathValue("id"))
}
