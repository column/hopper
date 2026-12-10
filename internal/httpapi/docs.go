package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/column/hopper/internal/store"
)

// docRaw serves a doc's file: markdown and diffs as text, which the page
// renders without markup, and images as themselves.
func (srv *Server) docRaw(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
	defer cancel()
	doc, data, err := srv.flow.DocRaw(ctx, r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	h := w.Header()
	h.Set("Content-Type", store.ServedType(doc.Kind, data))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", "default-src 'none'")
	h.Set("Cache-Control", "private, max-age=31536000, immutable")
	if _, err := w.Write(data); err != nil {
		slog.Debug("write doc", "doc", doc.ID, "err", err)
	}
}
