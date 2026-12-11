package api

import (
	"context"
	"encoding/json"
	"time"
)

func (srv *Server) waitUntil(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		SessionID string    `json:"session_id"`
		Until     time.Time `json:"until"`
		Reason    string    `json:"reason"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	for _, f := range [][2]string{{"session_id", p.SessionID}, {"reason", p.Reason}} {
		if err := required(f[0], f[1]); err != nil {
			return nil, err
		}
	}
	if p.Until.IsZero() {
		return nil, invalidf("until is required")
	}
	return srv.flow.WaitUntil(ctx, p.SessionID, p.Until, p.Reason)
}
