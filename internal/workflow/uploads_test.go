package workflow

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

func TestAnUploadIsSavedUnderItsTaskWhereTheAgentCanReadIt(t *testing.T) {
	t.Parallel()
	h := newHarness(t)
	h.withDocs()
	h.ready(h.sess.ID)
	png := append([]byte("\x89PNG\r\n\x1a\n"), bytes.Repeat([]byte{0}, 32)...)

	up, err := h.flow.SaveUpload(h.ctx, h.sess.ID, png)
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(filepath.Dir(up.Path)) != "uploads" || filepath.Base(filepath.Dir(filepath.Dir(up.Path))) != h.task.ID || !strings.HasSuffix(up.Path, ".png") {
		t.Errorf("path = %s, want <docs>/%s/uploads/<name>.png", up.Path, h.task.ID)
	}
	if data, err := os.ReadFile(up.Path); err != nil || !bytes.Equal(data, png) {
		t.Errorf("saved %d bytes, %v", len(data), err)
	}
	again, err := h.flow.SaveUpload(h.ctx, h.sess.ID, png)
	if err != nil || again.Path == up.Path {
		t.Errorf("a second upload = %+v, %v; want its own file", again, err)
	}

	for name, data := range map[string][]byte{"empty": nil, "text": []byte("not an image"), "huge": append(png, make([]byte, MaxUploadBytes)...)} {
		if _, err := h.flow.SaveUpload(h.ctx, h.sess.ID, data); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
