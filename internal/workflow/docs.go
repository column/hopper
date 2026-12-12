package workflow

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// maxDiffBytes keeps a snapshot well under what the page's relay reads in
// one reply.
const maxDiffBytes = 4 << 20

// diffSnapshot is a task's diff written to its docs directory, waiting for
// the doc row that lists it. A snapshot no row came to use is removed. patch
// is the whole diff's patch ID, which a grant on the card names; a daemon with
// no docs directory takes only that.
type diffSnapshot struct {
	id    string
	path  string
	title string
	patch string
	used  bool
	// plan is the terraform plan of the diff's HEAD, shown beside it.
	plan *diffSnapshot
}

// takeDiff snapshots the task's diff for a review card. A task with no
// worktree or no changes, or a daemon with no docs directory, has none; a
// failure is logged and the card goes out without one.
//
// It also dials the box ports the task links, outside any transaction, so a
// look card raised with the snapshot knows which dev servers answer.
func (s *Service) takeDiff(ctx context.Context, taskID string) *diffSnapshot {
	s.probeBox(ctx, taskID)
	snap, err := s.snapshotDiff(ctx, taskID)
	if err != nil {
		slog.Warn("could not snapshot the diff; the review card goes out without it", "task", taskID, "err", err)
		return nil
	}
	if snap != nil && snap.path != "" {
		if snap.plan, err = s.snapshotPlan(ctx, taskID); err != nil {
			slog.Warn("could not snapshot the terraform plan; the review card goes out without it", "task", taskID, "err", err)
		}
	}
	return snap
}

// snapshotPlan writes the terraform plan of the task's HEAD as a doc, if its
// diff needs one and has one.
func (s *Service) snapshotPlan(ctx context.Context, taskID string) (*diffSnapshot, error) {
	c, err := s.taskPlan(ctx, taskID)
	if err != nil || len(c.Plans) == 0 {
		return nil, err
	}
	id := store.NewDocID()
	path := filepath.Join(s.docsDir, taskID, id+".md")
	if err := writeFileAtomic(path, []byte(c.planMarkdown())); err != nil {
		return nil, err
	}
	return &diffSnapshot{id: id, path: path, title: "Terraform plan of " + c.roots()}, nil
}

func (s *Service) snapshotDiff(ctx context.Context, taskID string) (*diffSnapshot, error) {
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
	if len(diff) == 0 && pushedUnapproved(*t) {
		c, err := git.CommitChange(ctx, t.Worktree, t.LandedSHA)
		if err != nil {
			return nil, err
		}
		return s.snapshotChange(ctx, *t, c)
	}
	return s.snapshot(ctx, *t, diff)
}

// snapshotChange snapshots the diff of change c, in the task's worktree.
func (s *Service) snapshotChange(ctx context.Context, t store.Task, c git.Change) (*diffSnapshot, error) {
	diff, err := c.Diff(ctx, t.Worktree)
	if err != nil {
		return nil, err
	}
	return s.snapshot(ctx, t, diff)
}

func (s *Service) snapshot(ctx context.Context, t store.Task, diff []byte) (*diffSnapshot, error) {
	if len(diff) == 0 {
		return nil, nil
	}
	patch, err := git.PatchIDOf(ctx, t.Worktree, diff)
	if err != nil {
		return nil, err
	}
	if s.docsDir == "" {
		return &diffSnapshot{patch: patch}, nil
	}
	diff, title := trimDiff(diff, maxDiffBytes)
	dir := filepath.Join(s.docsDir, t.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", dir, err)
	}
	id := store.NewDocID()
	path := filepath.Join(dir, id+".diff")
	if err := writeFileAtomic(path, diff); err != nil {
		return nil, err
	}
	return &diffSnapshot{id: id, path: path, title: title, patch: patch}, nil
}

// settle removes the snapshot's file unless a doc row that committed uses it.
func (d *diffSnapshot) settle(err error) {
	if d == nil {
		return
	}
	d.plan.settle(err)
	if d.path == "" || (d.used && err == nil) {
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

const (
	// MaxShowBytes and MaxShownDocs bound what an agent shows Ben.
	MaxShowBytes = 10 << 20
	MaxShownDocs = 50
)

// imageTypes are the image formats a doc may be, by sniffed content type.
var imageTypes = map[string]string{
	"image/png":  ".png",
	"image/jpeg": ".jpg",
	"image/gif":  ".gif",
	"image/webp": ".webp",
}

// Show copies a markdown file or an image into the task's docs directory and
// records it as a doc, so Ben can read and comment on it.
func (s *Service) Show(ctx context.Context, sessionID, path, title string) (*store.Doc, error) {
	if err := validate.OptionalText("title", title, docTitleLimit); err != nil {
		return nil, err
	}
	return s.show(ctx, sessionID, path, title, false)
}

// AttachImage is Show for an image only, such as a screenshot, labelled like
// a link. The page shows the task's images in its gallery, and the pr skill
// puts them on the PR.
func (s *Service) AttachImage(ctx context.Context, sessionID, path, label string) (*store.Doc, error) {
	label = strings.TrimSpace(label)
	if err := validate.OptionalText("label", label, LinkLabelLimit); err != nil {
		return nil, err
	}
	if strings.ContainsAny(label, "\r\n") {
		return nil, validate.Errorf("the label is one line")
	}
	return s.show(ctx, sessionID, path, label, true)
}

// TaskImages is a task's images, oldest first.
type TaskImages struct {
	TaskID string      `json:"task_id"`
	Images []store.Doc `json:"images"`
}

// Images is the session's task's images, but the hidden ones.
func (s *Service) Images(ctx context.Context, sessionID string) (*TaskImages, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	docs, err := s.store.ListDocs(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	out := &TaskImages{TaskID: sess.TaskID, Images: []store.Doc{}}
	for _, d := range docs {
		if d.Kind == store.DocImage && d.HiddenAt.IsZero() {
			out.Images = append(out.Images, d)
		}
	}
	return out, nil
}

func (s *Service) show(ctx context.Context, sessionID, path, title string, imageOnly bool) (*store.Doc, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if s.docsDir == "" {
		return nil, errors.New("this daemon keeps no docs")
	}
	data, kind, ext, err := readShown(path)
	if err != nil {
		return nil, err
	}
	if imageOnly && kind != store.DocImage {
		return nil, validate.Errorf("%s is not a PNG, JPEG, GIF or WebP image; show a document with hopper show", path)
	}
	if title == "" {
		title = request.ItemTitleWithin(filepath.Base(path))
	}
	dir := filepath.Join(s.docsDir, sess.TaskID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", dir, err)
	}
	id := store.NewDocID()
	dest := filepath.Join(dir, id+ext)
	if err := writeFileAtomic(dest, data); err != nil {
		return nil, err
	}
	var doc *store.Doc
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		docs, err := tx.ListDocs(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		shown := 0
		for _, d := range docs {
			if d.Kind != store.DocDiff && d.HiddenAt.IsZero() {
				shown++
			}
		}
		if shown >= MaxShownDocs {
			return validate.Errorf("%s already shows %d documents, the most a task may; hide one you are done with: hopper show rm <doc>", sess.TaskID, MaxShownDocs)
		}
		doc, err = tx.CreateDoc(ctx, store.Doc{ID: id, TaskID: sess.TaskID, Kind: kind, Title: title, Path: dest})
		return err
	})
	if err != nil {
		if rmErr := os.Remove(dest); rmErr != nil && !errors.Is(rmErr, os.ErrNotExist) {
			slog.Warn("remove a doc that was not recorded", "path", dest, "err", rmErr)
		}
		return nil, err
	}
	slog.Info("doc shown", "task", doc.TaskID, "doc", doc.ID, "kind", doc.Kind)
	return doc, nil
}

const docTitleLimit = 120

// HideDoc puts away a doc of the session's task that the work no longer
// needs, such as a screenshot of a finished change. Ben can still open it.
func (s *Service) HideDoc(ctx context.Context, sessionID, docID string) (*store.Doc, error) {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return s.setDocHidden(ctx, sess.TaskID, docID, true)
}

// SetDocHidden is Ben hiding a doc from the page, or showing it again.
func (s *Service) SetDocHidden(ctx context.Context, docID string, hidden bool) (*store.Doc, error) {
	return s.setDocHidden(ctx, "", docID, hidden)
}

// setDocHidden hides or shows the doc; taskID, when set, is the only task
// whose doc it may be.
func (s *Service) setDocHidden(ctx context.Context, taskID, docID string, hidden bool) (*store.Doc, error) {
	var doc *store.Doc
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		d, err := tx.GetDoc(ctx, docID)
		if err != nil {
			return err
		}
		if taskID != "" && d.TaskID != taskID {
			return fmt.Errorf("doc %s of task %s: %w", docID, taskID, store.ErrNotFound)
		}
		doc, err = tx.SetDocHidden(ctx, docID, hidden)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("doc hidden", "task", doc.TaskID, "doc", doc.ID, "hidden", hidden)
	return doc, nil
}

// readShown reads a file an agent shows, and says what kind of doc it is.
func readShown(path string) ([]byte, store.DocKind, string, error) {
	if !filepath.IsAbs(path) {
		return nil, "", "", validate.Errorf("%s is not an absolute path", path)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, "", "", validate.Errorf("cannot read %s: %v", path, err)
	}
	if !info.Mode().IsRegular() {
		return nil, "", "", validate.Errorf("%s is not a file", path)
	}
	if info.Size() > MaxShowBytes {
		return nil, "", "", validate.Errorf("%s is %d bytes; a doc is at most 10 MB", path, info.Size())
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, "", "", validate.Errorf("cannot read %s: %v", path, err)
	}
	if len(data) > MaxShowBytes {
		return nil, "", "", validate.Errorf("%s is over 10 MB; a doc is at most 10 MB", path)
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".md", ".markdown":
		if !utf8.Valid(data) {
			return nil, "", "", validate.Errorf("%s is not UTF-8 text", path)
		}
		return data, store.DocMarkdown, ".md", nil
	}
	if ext, ok := imageTypes[http.DetectContentType(data)]; ok {
		return data, store.DocImage, ext, nil
	}
	return nil, "", "", validate.Errorf("%s is neither markdown (.md) nor a PNG, JPEG, GIF or WebP image; only those can be shown", path)
}

func writeFileAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
