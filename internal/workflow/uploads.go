package workflow

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/column/hopper/internal/ids"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// MaxUploadBytes is the largest image Ben can drop or paste into a terminal.
const MaxUploadBytes = 20 << 20

// Upload is an image Ben dropped or pasted into a session's terminal, saved
// on the daemon's machine where the agent can read it.
type Upload struct {
	Path string `json:"path"`
}

// SaveUpload keeps an image Ben gave a session's terminal under its task's
// docs, in uploads/, and returns its path for the page to type into the
// prompt: an agent's harness reads a pasted image path as the image.
func (s *Service) SaveUpload(ctx context.Context, sessionID string, data []byte) (*Upload, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if s.docsDir == "" {
		return nil, errors.New("this daemon keeps no docs")
	}
	if len(data) == 0 {
		return nil, validate.Errorf("the upload is empty")
	}
	if len(data) > MaxUploadBytes {
		return nil, validate.Errorf("the image is %d bytes; an upload is at most %d MB", len(data), MaxUploadBytes>>20)
	}
	ext, ok := imageTypes[http.DetectContentType(data)]
	if !ok {
		return nil, validate.Errorf("only a PNG, JPEG, GIF or WebP image can be dropped into a terminal")
	}
	dir := filepath.Join(s.docsDir, sess.TaskID, "uploads")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", dir, err)
	}
	name := s.now().UTC().Format("20060102-150405") + "-" + strings.TrimPrefix(store.NewDocID(), ids.Doc+"_") + ext
	dest := filepath.Join(dir, name)
	if err := writeFileAtomic(dest, data); err != nil {
		return nil, err
	}
	slog.Info("saved an upload", "session", sessionID, "task", sess.TaskID, "path", dest, "bytes", len(data))
	return &Upload{Path: dest}, nil
}
