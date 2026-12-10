package web

import (
	"context"
	"net/http"
)

func (s *Server) listGrants(w http.ResponseWriter, r *http.Request) {
	s.serveRun(w, r, func(ctx context.Context) (any, error) { return s.runs.Grants(ctx) })
}

// approveGrant takes the digest of the grant request as the card showed it,
// and the duration and run cap Ben chose, which may only be lower than
// asked; empty or zero keep what was asked.
func (s *Server) approveGrant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Digest   string `json:"digest"`
		Duration string `json:"duration"`
		MaxRuns  int    `json:"max_runs"`
	}
	if !decodeRequest(w, r, &body) {
		return
	}
	s.serveRun(w, r, func(ctx context.Context) (any, error) {
		return s.runs.ApproveGrant(ctx, r.PathValue("id"), body.Digest, body.Duration, body.MaxRuns)
	})
}

func (s *Server) denyGrant(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
	}
	if !decodeRequest(w, r, &body) {
		return
	}
	s.serveRun(w, r, func(ctx context.Context) (any, error) {
		return struct{}{}, s.runs.DenyGrant(ctx, r.PathValue("id"), body.Reason)
	})
}

func (s *Server) revokeGrant(w http.ResponseWriter, r *http.Request) {
	s.serveRun(w, r, func(ctx context.Context) (any, error) { return s.runs.RevokeGrant(ctx, r.PathValue("id")) })
}
