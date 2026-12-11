package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/column/hopper/internal/validate"
)

const (
	pageNoteTextLimit   = 200
	pageNoteFieldsLimit = 20
	pageNoteValueLimit  = 500
)

// pageNote writes what the page reports about itself to the daemon's log,
// for a state of the page nothing on the box records, such as a task that
// shows Needs you with no card.
func (srv *Server) pageNote(_ context.Context, r *http.Request) (any, error) {
	var body struct {
		Note   string            `json:"note"`
		TaskID string            `json:"task_id"`
		Fields map[string]string `json:"fields"`
	}
	if err := decodeBody(r, &body); err != nil {
		return nil, err
	}
	if body.Note == "" {
		return nil, validate.Errorf("a page note needs note")
	}
	if err := validate.Text("note", body.Note, pageNoteTextLimit); err != nil {
		return nil, err
	}
	if len(body.Fields) > pageNoteFieldsLimit {
		return nil, validate.Errorf("%d fields; the limit is %d", len(body.Fields), pageNoteFieldsLimit)
	}
	attrs := []any{"note", body.Note, "task", body.TaskID}
	for k, v := range body.Fields {
		if err := validate.Text(k, v, pageNoteValueLimit); err != nil {
			return nil, err
		}
		attrs = append(attrs, "page_"+k, v)
	}
	slog.Info("page note", attrs...)
	return map[string]bool{"logged": true}, nil
}
