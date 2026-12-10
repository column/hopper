package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/column/hopper/internal/workflow"
)

// decisionTimeout bounds reporting a grant decision, which the daemon holds
// until the session's turn ends and it can tell the agent.
const decisionTimeout = 30 * time.Minute

func (d *Daemon) OpenGrants(ctx context.Context) ([]workflow.GrantView, error) {
	ctx, cancel := context.WithTimeout(ctx, d.snapshotTimeout)
	defer cancel()
	reply, err := d.Relay(ctx, http.MethodGet, "/v1/grants/open", nil)
	if err != nil {
		return nil, err
	}
	if err := reply.err(); err != nil {
		return nil, fmt.Errorf("get open run grants: %w", err)
	}
	var grants []workflow.GrantView
	if err := json.Unmarshal(reply.Body, &grants); err != nil {
		return nil, fmt.Errorf("decode open run grants: %w", err)
	}
	return grants, nil
}

func (d *Daemon) DecideGrant(
	ctx context.Context,
	requestID string,
	decision workflow.GrantDecision,
) error {
	ctx, cancel := context.WithTimeout(ctx, decisionTimeout)
	defer cancel()
	body, err := json.Marshal(decision)
	if err != nil {
		return fmt.Errorf("encode the decision on %s: %w", requestID, err)
	}
	path := "/v1/grants/" + url.PathEscape(requestID) + "/decision"
	reply, err := d.Relay(ctx, http.MethodPost, path, body)
	if err != nil {
		return err
	}
	if err := reply.err(); err != nil {
		return fmt.Errorf("post %s: %w", path, err)
	}
	return nil
}
