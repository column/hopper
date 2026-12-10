package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
)

// docRaw serves a doc's file as text. Only diffs are kept so far; the page
// renders them, so nothing in one is served as markup.
func (srv *Server) docRaw(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	doc, data, err := srv.flow.DocRaw(ctx, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if doc.Kind != store.DocDiff && doc.Kind != store.DocMarkdown {
		writeError(w, &api.Error{Code: api.CodeNotFound, Message: "doc " + doc.ID + " is a " + string(doc.Kind) + ", which is not served yet"})
		return
	}
	h := w.Header()
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	if _, err := w.Write(data); err != nil {
		slog.Debug("write doc", "doc", doc.ID, "err", err)
	}
}
