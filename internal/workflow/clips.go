package workflow

import (
	"context"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
	"github.com/column/hopper/internal/validate"
)

const (
	ClipLabelLimit = 60
	// ClipTextLimit is Slack's limit on a message.
	ClipTextLimit = 40000
)

// SetClip puts text on the session's task for Ben to copy, or replaces the
// text of the clip with the label. Blank lines around the text go, so a
// heredoc's last newline is not copied.
func (s *Service) SetClip(ctx context.Context, sessionID, label, text string) (task.Clip, error) {
	label = strings.TrimSpace(label)
	text = strings.TrimRight(strings.TrimLeft(text, "\r\n"), " \t\r\n")
	if err := validate.Text("label", label, ClipLabelLimit); err != nil {
		return task.Clip{}, err
	}
	if strings.ContainsAny(label, "\r\n") {
		return task.Clip{}, validate.Errorf("the label is one line")
	}
	if err := validate.Text("text", text, ClipTextLimit); err != nil {
		return task.Clip{}, err
	}
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return task.Clip{}, err
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		events, err := tx.ClipEvents(ctx, sess.TaskID)
		if err != nil {
			return err
		}
		for _, c := range task.FoldClips(clipChanges(events)) {
			if c.Label == label && c.Text == text {
				return nil
			}
		}
		return tx.SetClip(ctx, sess.TaskID, store.ClipChange{Label: label, Text: text, SessionID: sess.ID})
	})
	if err != nil {
		return task.Clip{}, err
	}
	slog.Info("clip set", "task", sess.TaskID, "session", sess.ID, "label", label, "chars", len(text))
	return task.Clip{Label: label, Text: text}, nil
}

// RemoveClip removes a clip from the session's task.
func (s *Service) RemoveClip(ctx context.Context, sessionID, label string) error {
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return err
	}
	return s.removeClip(ctx, sess.TaskID, sess.ID, label)
}

// RemoveTaskClip is Ben removing a clip from the page.
func (s *Service) RemoveTaskClip(ctx context.Context, taskID, label string) error {
	if _, err := s.store.GetTask(ctx, taskID); err != nil {
		return err
	}
	return s.removeClip(ctx, taskID, "", label)
}

func (s *Service) removeClip(ctx context.Context, taskID, sessionID, label string) error {
	label = strings.TrimSpace(label)
	if label == "" {
		return validate.Errorf("label is required")
	}
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		events, err := tx.ClipEvents(ctx, taskID)
		if err != nil {
			return err
		}
		for _, c := range task.FoldClips(clipChanges(events)) {
			if c.Label == label {
				return tx.RemoveClip(ctx, taskID, store.ClipChange{Label: label, SessionID: sessionID})
			}
		}
		return validate.Errorf("task %s has no clip %q", taskID, label)
	})
	if err != nil {
		return err
	}
	slog.Info("clip removed", "task", taskID, "session", sessionID, "label", label)
	return nil
}

// Clips is the task's clips, in the order its agents added them.
func (s *Service) Clips(ctx context.Context, taskID string) ([]task.Clip, error) {
	events, err := s.store.ClipEvents(ctx, taskID)
	if err != nil {
		return nil, err
	}
	return task.FoldClips(clipChanges(events)), nil
}

// SessionClips is the clips of the session's task.
func (s *Service) SessionClips(ctx context.Context, sessionID string) ([]task.Clip, error) {
	sess, err := s.store.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return s.Clips(ctx, sess.TaskID)
}

func clipChanges(events []store.ClipEvent) []task.ClipChange {
	changes := make([]task.ClipChange, 0, len(events))
	for _, e := range events {
		changes = append(changes, task.ClipChange{Set: e.Type == store.EventClipSet, Label: e.Change.Label, Text: e.Change.Text})
	}
	return changes
}
