package workflow

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestAnAttachedImageIsKeptAndListedWithTheTasksImages(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.ready(h.sess.ID)
	dir := t.TempDir()
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 32)...)
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}

	before, err := h.flow.AttachImage(h.ctx, h.sess.ID, write("before.png", png), "  Before  ")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if before.Kind != store.DocImage || before.Title != "Before" {
		t.Errorf("attached = %+v, want an image titled Before", before)
	}
	h.show("plan.md", []byte("# Plan\n"))
	after, err := h.flow.AttachImage(h.ctx, h.sess.ID, write("after.png", png), "")
	if err != nil {
		t.Fatalf("attach: %v", err)
	}
	if after.Title != "after.png" {
		t.Errorf("unlabelled title = %q, want the file name", after.Title)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	dir = t.TempDir()
	if _, data, err := h.flow.DocRaw(h.ctx, before.ID); err != nil || !bytes.Equal(data, png) {
		t.Errorf("raw after the scratch file went = %d bytes, %v", len(data), err)
	}

	got, err := h.flow.Images(h.ctx, h.sess.ID)
	if err != nil {
		t.Fatalf("images: %v", err)
	}
	if got.TaskID != h.task.ID || len(got.Images) != 2 || got.Images[0].ID != before.ID || got.Images[1].ID != after.ID {
		t.Errorf("images = %+v, want %s's two images oldest first and not the plan", got, h.task.ID)
	}

	md := write("notes.md", []byte("# Notes\n"))
	_, err = h.flow.AttachImage(h.ctx, h.sess.ID, md, "")
	wantInvalid(t, err, "not a PNG, JPEG, GIF or WebP image")
	_, err = h.flow.AttachImage(h.ctx, h.sess.ID, write("x.png", png), strings.Repeat("a", LinkLabelLimit+1))
	wantInvalid(t, err, "label")
	_, err = h.flow.AttachImage(h.ctx, h.sess.ID, write("y.png", png), "one\ntwo")
	wantInvalid(t, err, "one line")
}
