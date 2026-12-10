package httpapi

import (
	"context"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

// draftComment saves a comment of Ben's as a draft: a new thread on a doc,
// or a reply in one of his threads.
func (srv *Server) draftComment(ctx context.Context, r *http.Request) (any, error) {
	var d workflow.Draft
	if err := decodeBody(r, &d); err != nil {
		return nil, err
	}
	if (d.DocID == "") == (d.ThreadID == "") {
		return nil, &api.Error{Code: api.CodeInvalidParams, Message: "a comment names a doc_id for a new thread or a thread_id to reply in"}
	}
	return srv.flow.DraftComment(ctx, d)
}

// changeComment edits a draft's text, or resolves a thread.
func (srv *Server) changeComment(ctx context.Context, r *http.Request) (any, error) {
	var p struct {
		Body  *string            `json:"body"`
		State store.CommentState `json:"state"`
	}
	if err := decodeBody(r, &p); err != nil {
		return nil, err
	}
	id := r.PathValue("id")
	switch {
	case p.Body != nil && p.State == "":
		return srv.flow.EditDraft(ctx, id, *p.Body)
	case p.Body == nil && p.State == store.CommentResolved:
		return srv.flow.ResolveThread(ctx, id)
	}
	return nil, &api.Error{Code: api.CodeInvalidParams, Message: `change a draft's "body", or set "state" to "resolved"`}
}

func (srv *Server) deleteComment(ctx context.Context, r *http.Request) (any, error) {
	return srv.flow.DeleteDraft(ctx, r.PathValue("id"))
}

// sendComments answers the task's open review card with Ben's drafts. A card
// an agent raised waits for its session to take the comments, and carries on
// if the caller hangs up, as answering does.
func (srv *Server) sendComments(ctx context.Context, r *http.Request) (any, error) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), answerTimeout)
	defer cancel()
	return srv.flow.SendComments(ctx, r.PathValue("id"))
}
