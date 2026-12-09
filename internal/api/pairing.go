package api

import (
	"context"
	"encoding/json"
)

func (srv *Server) pairingCreate(ctx context.Context, _ json.RawMessage) (any, error) {
	return srv.store.CreatePairing(ctx)
}
