package workflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// maxDiffBytes keeps a snapshot well under what the page's relay reads in
// one reply.
const maxDiffBytes = 4 << 20

// diffSnapshot is a task's diff written to its docs directory, waiting for
// the doc row that lists it. A snapshot no row came to use is removed.
type diffSnapshot struct {
	id    string
	path  string
	title string
	used  bool
}

// takeDiff snapshots the task's diff for a review card. A task with no
// worktree or no changes, or a daemon with no docs directory, has none; a
// failure is logged and the card goes out without one.
func (s *Service) takeDiff(ctx context.Context, taskID string) *diffSnapshot {
	snap, err := s.snapshotDiff(ctx, taskID)
	if err != nil {
		slog.Warn("could not snapshot the diff; the review card goes out without it", "task", taskID, "err", err)
		return nil
	}
	return snap
}

func (s *Service) snapshotDiff(ctx context.Context, taskID string) (*diffSnapshot, error) {
	if s.docsDir == "" {
		return nil, nil
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Worktree == "" {
		return nil, nil
	}
	diff, err := git.DiffFromBase(ctx, t.Worktree)
	if err != nil {
		return nil, err
	}
	if len(diff) == 0 {
		return nil, nil
	}
	diff, title := trimDiff(diff, maxDiffBytes)
	dir := filepath.Join(s.docsDir, taskID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", dir, err)
	}
	id := store.NewDocID()
	path := filepath.Join(dir, id+".diff")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, diff, 0o600); err != nil {
		return nil, fmt.Errorf("write the diff: %w", err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return nil, fmt.Errorf("write the diff: %w", err)
	}
	return &diffSnapshot{id: id, path: path, title: title}, nil
}

// settle removes the snapshot's file unless a doc row that committed uses it.
func (d *diffSnapshot) settle(err error) {
	if d == nil || (d.used && err == nil) {
		return
	}
	if rmErr := os.Remove(d.path); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
		slog.Warn("remove an unused diff snapshot", "path", d.path, "err", rmErr)
	}
}

// add records the snapshot as a doc of the task's for round.
func (d *diffSnapshot) add(ctx context.Context, tx store.Tx, taskID string, round int) (*store.Doc, error) {
	doc, err := tx.CreateDoc(ctx, store.Doc{ID: d.id, TaskID: taskID, Kind: store.DocDiff, Title: d.title, Path: d.path, Round: round})
	if err != nil {
		return nil, err
	}
	d.used = true
	return doc, nil
}

// trimDiff keeps whole files of a diff while they fit in limit; a first file
// larger than limit is cut at a line. The title says when files were left out.
func trimDiff(diff []byte, limit int) ([]byte, string) {
	files := splitFiles(diff)
	if len(diff) <= limit {
		return diff, diffTitle(len(files), len(files))
	}
	var kept []byte
	n := 0
	for _, f := range files {
		if len(kept)+len(f) > limit {
			break
		}
		kept = append(kept, f...)
		n++
	}
	if n == 0 {
		cut := bytes.LastIndexByte(files[0][:limit], '\n')
		return files[0][:cut+1], fmt.Sprintf("Diff (the first of %d files, cut short)", len(files))
	}
	return kept, diffTitle(n, len(files))
}

func splitFiles(diff []byte) [][]byte {
	const marker = "\ndiff --git "
	var files [][]byte
	for {
		i := bytes.Index(diff, []byte(marker))
		if i < 0 {
			return append(files, diff)
		}
		files = append(files, diff[:i+1])
		diff = diff[i+1:]
	}
}

func diffTitle(kept, total int) string {
	switch {
	case kept < total:
		return fmt.Sprintf("Diff (first %d of %d files)", kept, total)
	case total == 1:
		return "Diff (1 file)"
	default:
		return fmt.Sprintf("Diff (%d files)", total)
	}
}

// SnapshotDiff records the task's diff now, as the task page asks.
func (s *Service) SnapshotDiff(ctx context.Context, taskID string) (*store.Doc, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if t.Kind != store.TaskKindTask || t.Worktree == "" {
		return nil, validate.Errorf("%s has no worktree to take a diff of", taskID)
	}
	if s.docsDir == "" {
		return nil, errors.New("this daemon keeps no docs")
	}
	snap, err := s.snapshotDiff(ctx, taskID)
	if err != nil {
		return nil, err
	}
	if snap == nil {
		return nil, validate.Errorf("%s has no changes from its base", taskID)
	}
	var doc *store.Doc
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		doc, err = snap.add(ctx, tx, taskID, 0)
		return err
	})
	snap.settle(err)
	return doc, err
}

// DocRaw is a doc and its file.
func (s *Service) DocRaw(ctx context.Context, id string) (*store.Doc, []byte, error) {
	doc, err := s.store.GetDoc(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	if s.docsDir == "" {
		return nil, nil, errors.New("this daemon keeps no docs")
	}
	rel, err := filepath.Rel(s.docsDir, doc.Path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return nil, nil, fmt.Errorf("doc %s is not under %s", id, s.docsDir)
	}
	data, err := os.ReadFile(doc.Path)
	if err != nil {
		return nil, nil, fmt.Errorf("read doc %s: %w", id, err)
	}
	return doc, data, nil
}
