package workflow

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

// ReviewComment is one of Ben's comments from a review he finished in Crit:
// lines of a file in the diff, a whole file (no lines), or the whole review
// (no file).
type ReviewComment struct {
	File  string
	Side  string
	From  int
	To    int
	Quote string
	Body  string
}

// ReviewTarget is what Crit reviews for a task: its worktree, from where its
// work left Base, for its open review card (Card is empty with none).
type ReviewTarget struct {
	Dir  string
	Base string
	Card string
}

// CritTarget is the task's worktree and open review card, which Crit serves
// for Ben to review.
func (s *Service) CritTarget(ctx context.Context, taskID string) (ReviewTarget, error) {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return ReviewTarget{}, err
	}
	if t.Worktree == "" {
		return ReviewTarget{}, validate.Errorf("task %s has no worktree to review", t.ID)
	}
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: t.ID, Type: store.RequestReview})
	if err != nil {
		return ReviewTarget{}, err
	}
	base, err := git.OriginHead(ctx, t.Worktree)
	if err != nil {
		return ReviewTarget{}, err
	}
	target := ReviewTarget{Dir: t.Worktree, Base: base}
	if len(open) > 0 {
		target.Card = open[len(open)-1].ID
	}
	return target, nil
}

// CritPort is the box port of the task's open Crit review, or 0.
func (s *Service) CritPort(taskID string) int {
	if s.critPort == nil {
		return 0
	}
	return s.critPort(taskID)
}

// FinishReview answers the review card Ben reviewed in Crit: no comments
// approves it, and comments go to the coder as threads on the card's diff,
// as "Send comments" sends drafts. Comments with the card no longer open are
// an error, so crit keeps them for the next round; so is a failed send, which
// leaves no drafts behind to be sent twice.
func (s *Service) FinishReview(ctx context.Context, taskID, cardID string, comments []ReviewComment) error {
	card, err := s.store.GetRequest(ctx, cardID)
	if err != nil {
		return err
	}
	if card.TaskID != taskID || card.Type != store.RequestReview {
		return validate.Errorf("%s is not a review card of task %s", cardID, taskID)
	}
	if card.State != store.RequestOpen {
		if len(comments) == 0 {
			slog.Info("a crit review was approved after its card closed", "task", taskID, "card", cardID)
			return nil
		}
		return validate.Errorf("review card %s closed before its %d crit comments were sent", cardID, len(comments))
	}
	if len(comments) == 0 {
		_, _, err := s.Answer(ctx, card.ID, request.Answer{Option: 1})
		return err
	}
	docID, err := s.cardDiff(ctx, *card)
	if err != nil {
		return err
	}
	var drafted []string
	err = func() error {
		for _, c := range comments {
			for i, body := range chunks(strings.TrimSpace(c.Body), ThreadLimit) {
				d := Draft{DocID: docID, Anchor: critAnchor(c), Body: body}
				if i == 0 {
					d.Quote = clip(c.Quote, quoteLimit)
				}
				draft, err := s.DraftComment(ctx, d)
				if err != nil {
					return err
				}
				drafted = append(drafted, draft.ID)
			}
		}
		_, err := s.SendComments(ctx, taskID)
		return err
	}()
	if err != nil {
		for _, id := range drafted {
			if _, derr := s.DeleteDraft(ctx, id); derr != nil {
				slog.Warn("remove a crit comment's draft after a failed send", "task", taskID, "comment", id, "err", derr)
			}
		}
		return err
	}
	return nil
}

// chunks splits text into pieces of at most limit runes, so a long comment
// goes as several threads rather than losing its end.
func chunks(text string, limit int) []string {
	runes := []rune(text)
	var out []string
	for len(runes) > limit {
		out = append(out, string(runes[:limit]))
		runes = runes[limit:]
	}
	return append(out, string(runes))
}

// critAnchor places a comment from crit on the diff: lines of one side of a
// file, a whole file, or the whole diff.
func critAnchor(c ReviewComment) store.Anchor {
	a := store.Anchor{File: c.File}
	if c.File == "" || c.From < 1 {
		return a
	}
	a.From, a.To, a.Side = c.From, max(c.To, c.From), "new"
	if c.Side == "old" {
		a.Side = "old"
	}
	return a
}

// cardDiff is the diff the card lists, or a snapshot of the task's diff now
// for a card that lists none.
func (s *Service) cardDiff(ctx context.Context, card store.Request) (string, error) {
	var rv request.Review
	if err := json.Unmarshal(card.Payload, &rv); err == nil {
		for _, it := range rv.Items {
			if it.Kind == request.ItemDiff && it.DocID != "" {
				return it.DocID, nil
			}
		}
	}
	doc, err := s.SnapshotDiff(ctx, card.TaskID)
	if err != nil {
		return "", err
	}
	return doc.ID, nil
}
