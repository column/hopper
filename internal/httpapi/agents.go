package httpapi

import (
	"context"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

// switchAgent puts another harness or model in a task's role and starts its
// session again from the brief.
func (srv *Server) switchAgent(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Role    string `json:"role"`
		Harness string `json:"harness"`
		Model   string `json:"model"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.Role == "" {
		body.Role = string(store.SessionRoleMain)
	}
	id := r.PathValue("id")
	sess, err := srv.flow.SwitchAgent(ctx, workflow.AgentSwitch{
		TaskID: id, Role: store.SessionRole(body.Role), Harness: body.Harness, Model: body.Model,
	})
	if err != nil {
		return nil, err
	}
	started := []store.Session{}
	if sess != nil {
		started = append(started, *sess)
	}
	return srv.agentsChanged(ctx, id, started)
}

// restartTask restarts the task's sessions from the brief, changing nothing.
func (srv *Server) restartTask(ctx context.Context, r *http.Request) (any, error) {
	id := r.PathValue("id")
	started, err := srv.flow.RestartTask(ctx, id)
	if err != nil {
		return nil, err
	}
	if started == nil {
		started = []store.Session{}
	}
	return srv.agentsChanged(ctx, id, started)
}

func (srv *Server) agentsChanged(ctx context.Context, taskID string, started []store.Session) (any, error) {
	agents, err := srv.flow.Agents(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return api.AgentsChanged{Agents: agents, Started: started}, nil
}
