package httpapi

import (
	"context"
	"net/http"
)

// addTodo adds a todo Ben wrote on the page to the task, and tells its agent.
func (srv *Server) addTodo(ctx context.Context, r *http.Request) (any, error) {
	var body struct {
		Text string `json:"text"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	return srv.flow.AddBensTodo(ctx, r.PathValue("id"), body.Text)
}
