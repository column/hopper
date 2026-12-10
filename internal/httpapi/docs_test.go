package httpapi

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/testkit/gitorigin"
)

// TestDiffSnapshotAndRaw: the task page asks for a diff snapshot, the task's
// detail lists it, and the raw route serves it as plain text. A doc whose
// path is outside the docs directory is not served.
func TestDiffSnapshotAndRaw(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	o := gitorigin.New(t)
	if err := os.WriteFile(filepath.Join(o.Clone, "feature.txt"), []byte("<b>new</b>\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	task, err := h.store.CreateTask(ctx, store.Task{Title: "diffed", Stage: store.StageCoding, Worktree: o.Clone})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}

	var doc store.Doc
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+task.ID+"/actions/diff", h.token, ""), http.StatusOK, &doc)
	if doc.Kind != store.DocDiff || doc.Round != 0 || doc.Title != "Diff (1 file)" {
		t.Errorf("doc = %+v, want a diff taken on request", doc)
	}
	if rel, err := filepath.Rel(h.docs, doc.Path); err != nil || rel != filepath.Join(task.ID, doc.ID+".diff") {
		t.Errorf("doc path %s, want <docs>/%s/%s.diff", doc.Path, task.ID, doc.ID)
	}

	var detail TaskDetail
	h.getJSON("/v1/tasks/"+task.ID, &detail)
	if len(detail.Docs) != 1 || detail.Docs[0].ID != doc.ID {
		t.Errorf("detail docs = %+v, want the snapshot", detail.Docs)
	}

	resp := h.do(http.MethodGet, "/v1/docs/"+doc.ID+"/raw", h.token, "")
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(body), "+<b>new</b>") {
		t.Fatalf("raw: %d %q", resp.StatusCode, body)
	}
	if ct := resp.Header.Get("Content-Type"); ct != "text/plain; charset=utf-8" {
		t.Errorf("Content-Type %q", ct)
	}
	if ns := resp.Header.Get("X-Content-Type-Options"); ns != "nosniff" {
		t.Errorf("X-Content-Type-Options %q", ns)
	}
	decodeResponse(t, h.do(http.MethodGet, "/v1/docs/"+doc.ID+"/raw", "", ""), http.StatusUnauthorized, nil)
	decodeResponse(t, h.do(http.MethodGet, "/v1/docs/d-missing/raw", h.token, ""), http.StatusNotFound, nil)

	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var stray *store.Doc
	err = h.store.InTx(ctx, func(tx store.Tx) error {
		stray, err = tx.CreateDoc(ctx, store.Doc{TaskID: task.ID, Kind: store.DocDiff, Path: outside})
		return err
	})
	if err != nil {
		t.Fatalf("create stray doc: %v", err)
	}
	resp = h.do(http.MethodGet, "/v1/docs/"+stray.ID+"/raw", h.token, "")
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode == http.StatusOK || strings.Contains(string(body), "hunter2") {
		t.Errorf("a doc outside the docs dir was served: %d %q", resp.StatusCode, body)
	}

	clean, err := h.store.CreateTask(ctx, store.Task{Title: "clean", Stage: store.StageCoding, Worktree: gitorigin.New(t).Clone})
	if err != nil {
		t.Fatalf("create task: %v", err)
	}
	decodeResponse(t, h.do(http.MethodPost, "/v1/tasks/"+clean.ID+"/actions/diff", h.token, ""), http.StatusBadRequest, nil)
}
