package api

import (
	"context"
	"encoding/json"
)

// Build is a hopper binary's version and the commit it was built from.
type Build struct {
	Version string `json:"version"`
	Commit  string `json:"commit,omitempty"`
}

type DaemonStatus struct {
	Version string `json:"version"`
	PID     int    `json:"pid"`
	DB      string `json:"db"`
	Listen  string `json:"listen,omitempty"`
}

// WithStatus sets what daemon.status reports. Call it before Serve.
func (srv *Server) WithStatus(status DaemonStatus) *Server {
	srv.status = status
	return srv
}

func (srv *Server) daemonStatus(context.Context, json.RawMessage) (any, error) {
	return srv.status, nil
}
