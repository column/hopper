package api

import (
	"context"
	"encoding/json"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

// taskAgent switches a task's coder or reviewer to another harness or model.
func (srv *Server) taskAgent(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID  string `json:"task_id"`
		Role    string `json:"role"`
		Harness string `json:"harness"`
		Model   string `json:"model"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("task_id", p.TaskID); err != nil {
		return nil, err
	}
	if err := required("harness", p.Harness); err != nil {
		return nil, err
	}
	if p.Role == "" {
		p.Role = string(store.SessionRoleMain)
	}
	sess, err := srv.flow.SwitchAgent(ctx, workflow.AgentSwitch{
		TaskID: p.TaskID, Role: store.SessionRole(p.Role), Harness: p.Harness, Model: p.Model,
	})
	if err != nil {
		return nil, err
	}
	agents, err := srv.flow.Agents(ctx, p.TaskID)
	if err != nil {
		return nil, err
	}
	return AgentsChanged{Agents: agents, Started: sessionList(sess)}, nil
}

// taskRestart restarts a task's sessions from the brief without changing
// who holds each role.
func (srv *Server) taskRestart(ctx context.Context, params json.RawMessage) (any, error) {
	var p struct {
		TaskID string `json:"task_id"`
	}
	if err := decode(params, &p); err != nil {
		return nil, err
	}
	if err := required("task_id", p.TaskID); err != nil {
		return nil, err
	}
	started, err := srv.flow.RestartTask(ctx, p.TaskID)
	if err != nil {
		return nil, err
	}
	agents, err := srv.flow.Agents(ctx, p.TaskID)
	if err != nil {
		return nil, err
	}
	if started == nil {
		started = []store.Session{}
	}
	return AgentsChanged{Agents: agents, Started: started}, nil
}

// AgentsChanged is a task's agents after a switch or a restart, and the
// sessions it started.
type AgentsChanged struct {
	Agents  []workflow.AgentView `json:"agents"`
	Started []store.Session      `json:"started"`
}

func sessionList(sess *store.Session) []store.Session {
	if sess == nil {
		return []store.Session{}
	}
	return []store.Session{*sess}
}
