package workflow

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// GrantView is a grant request as the laptop reads it.
type GrantView struct {
	ID        string             `json:"id"`
	TaskID    string             `json:"task_id"`
	SessionID string             `json:"session_id,omitempty"`
	State     store.RequestState `json:"state"`
	CreatedAt time.Time          `json:"created_at"`
	Grant     run.Grant          `json:"run_grant"`
}

type GrantDecisionKind string

const (
	GrantApproved GrantDecisionKind = "approved"
	GrantDenied   GrantDecisionKind = "denied"
)

// GrantDecision is Ben's decision on a grant request as the laptop reports
// it: the grant it keeps, or why he denied it. It is the request's answer.
type GrantDecision struct {
	Decision   GrantDecisionKind `json:"decision"`
	RunGrantID string            `json:"run_grant_id,omitempty"`
	ExpiresAt  time.Time         `json:"expires_at,omitzero"`
	MaxRuns    int               `json:"max_runs,omitempty"`
	Reason     string            `json:"reason,omitempty"`
}

func (d GrantDecision) validate() error {
	switch d.Decision {
	case GrantApproved:
		if d.RunGrantID == "" || d.ExpiresAt.IsZero() || d.MaxRuns < 1 {
			return validate.Errorf("an approved grant needs its ID, when it expires and its run cap")
		}
		return nil
	case GrantDenied:
		return validate.Text("reason", d.Reason, run.ReasonLimit)
	}
	return validate.Errorf("decision %q is not approved or denied", d.Decision)
}

// RaiseGrant records a grant request with its run cap filled in. The laptop
// checks it again before Ben sees it.
func (s *Service) RaiseGrant(
	ctx context.Context,
	sessionID string,
	g run.Grant,
) (*store.Request, error) {
	g.MaxRuns = g.Runs()
	return s.raise(ctx, sessionID, store.RequestRunGrant, &request.Grant{Grant: g})
}

// OpenGrants are the grant requests awaiting Ben's decision on the laptop.
func (s *Service) OpenGrants(ctx context.Context) ([]GrantView, error) {
	requests, err := s.store.ListRequests(ctx, store.RequestFilter{Type: store.RequestRunGrant})
	if err != nil {
		return nil, err
	}
	views := make([]GrantView, 0, len(requests))
	for _, r := range requests {
		shape, err := request.Decode(r.Type, r.Payload)
		if err != nil {
			return nil, err
		}
		views = append(views, GrantView{
			ID:        r.ID,
			TaskID:    r.TaskID,
			SessionID: r.SessionID,
			State:     r.State,
			CreatedAt: r.CreatedAt,
			Grant:     shape.(*request.Grant).Grant,
		})
	}
	return views, nil
}

// DecideGrant is the laptop reporting Ben's decision on a grant request. As
// with an answer, the agent is told first and the decision recorded after.
func (s *Service) DecideGrant(
	ctx context.Context,
	id string,
	d GrantDecision,
) (*store.Request, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	if !s.claim(id) {
		return nil, fmt.Errorf("%s is already being decided; try again once that ends", id)
	}
	defer s.release(id)

	req, err := s.store.GetRequest(ctx, id)
	if err != nil {
		return nil, err
	}
	if req.Type != store.RequestRunGrant {
		return nil, validate.Errorf("%s is a %s, not a grant", id, req.Type)
	}
	if req.State != store.RequestOpen {
		return nil, validate.Errorf("%s is already %s", id, req.State)
	}
	shape, err := request.Decode(req.Type, req.Payload)
	if err != nil {
		return nil, err
	}
	msg := grantDecided(id, shape.(*request.Grant).Grant, d, s.now())
	if _, err := s.send(ctx, req.SessionID, msg); err != nil {
		return nil, fmt.Errorf("deliver the decision to %s (%s is still open): %w", req.SessionID, id, err)
	}
	answer, err := json.Marshal(d)
	if err != nil {
		return nil, fmt.Errorf("encode run grant decision: %w", err)
	}
	now := s.now()
	return s.store.UpdateRequest(ctx, id, store.EventRequestAnswered, func(r *store.Request) error {
		r.State, r.Answer, r.AnsweredAt = store.RequestAnswered, answer, now
		return nil
	})
}
