package httpapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/crit"
	"github.com/column/hopper/internal/validate"
)

const codeNoCrit api.ErrorCode = "crit_not_installed"

// Critic serves a task's review in Crit on the box's loopback.
type Critic interface {
	Open(ctx context.Context, taskID, key, dir, base string) (crit.Session, error)
}

// WithCrit lets Ben review a task's diff in Crit.
func (srv *Server) WithCrit(c Critic) *Server {
	srv.crit = c
	return srv
}

// CritReview is where Crit serves a task's review on the box. Port is a box
// port, which only the task's box port tunnel reaches.
type CritReview struct {
	Port    int    `json:"port"`
	Session string `json:"session"`
	Card    string `json:"card"`
}

func (srv *Server) openCrit(ctx context.Context, r *http.Request) (any, error) {
	if srv.crit == nil {
		return nil, &api.Error{Code: codeNoCrit, Message: "this daemon does not serve Crit reviews"}
	}
	target, err := srv.flow.CritTarget(ctx, r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	if target.Card == "" {
		return nil, validate.Errorf("task %s has no review card open", r.PathValue("id"))
	}
	sess, err := srv.crit.Open(ctx, r.PathValue("id"), target.Card, target.Dir, target.Base)
	if errors.Is(err, crit.ErrNotInstalled) {
		return nil, &api.Error{Code: codeNoCrit, Message: err.Error()}
	}
	if err != nil {
		return nil, err
	}
	return CritReview{Port: sess.Port, Session: sess.ID, Card: target.Card}, nil
}
