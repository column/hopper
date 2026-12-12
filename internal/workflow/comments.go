package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	// ThreadLimit bounds a comment or a reply in a review thread, in characters.
	ThreadLimit = 2000
	quoteLimit  = 4000

	MessageComments store.MessageKind = "comments"
)

// Draft is a comment Ben writes: a new thread on lines of a doc, or, with
// ThreadID set, a reply in one of his threads.
type Draft struct {
	DocID    string       `json:"doc_id,omitempty"`
	ThreadID string       `json:"thread_id,omitempty"`
	Anchor   store.Anchor `json:"anchor"`
	Quote    string       `json:"quote,omitempty"`
	Body     string       `json:"body"`
}

// DraftComment saves Ben's comment as a draft. It goes to the coder with the
// rest of his drafts when he sends them.
func (s *Service) DraftComment(ctx context.Context, d Draft) (*store.Comment, error) {
	if err := validate.Text("comment", d.Body, ThreadLimit); err != nil {
		return nil, err
	}
	if err := validate.OptionalText("quote", d.Quote, quoteLimit); err != nil {
		return nil, err
	}
	var created *store.Comment
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		c := store.Comment{Body: d.Body, Author: store.AuthorBen, State: store.CommentDraft}
		if d.ThreadID != "" {
			root, err := threadRoot(ctx, tx, d.ThreadID)
			if err != nil {
				return err
			}
			if !isOpen(root) {
				return validate.Errorf("thread %s is %s; reply in an open thread that was sent", root.ID, root.State)
			}
			c.TaskID, c.DocID, c.ThreadID = root.TaskID, root.DocID, root.ID
		} else {
			doc, err := tx.GetDoc(ctx, d.DocID)
			if err != nil {
				return err
			}
			if err := checkAnchor(doc, d.Anchor); err != nil {
				return err
			}
			c.TaskID, c.DocID, c.Anchor, c.Quote = doc.TaskID, doc.ID, d.Anchor, d.Quote
		}
		round, err := benRound(ctx, tx, c.TaskID)
		if err != nil {
			return err
		}
		c.Round = round
		created, err = tx.CreateComment(ctx, c)
		return err
	})
	return created, err
}

// checkAnchor makes sure a new thread's anchor fits its doc: lines of a
// markdown doc, lines on a side of a file in a diff (or a whole file, or the
// whole diff, as Crit's file and review comments are), nothing on an image.
func checkAnchor(doc *store.Doc, a store.Anchor) error {
	lines := func() error {
		if a.From < 1 || a.To < a.From {
			return validate.Errorf("lines %d to %d are not a range", a.From, a.To)
		}
		return nil
	}
	switch doc.Kind {
	case store.DocMarkdown:
		if a.File != "" || a.Side != "" {
			return validate.Errorf("a comment on %s names lines, not a file", doc.ID)
		}
		return lines()
	case store.DocDiff:
		if a.From == 0 && a.To == 0 && a.Side == "" {
			return nil
		}
		if a.File == "" || (a.Side != "old" && a.Side != "new") {
			return validate.Errorf("a comment on the diff %s names a file and a side, old or new", doc.ID)
		}
		return lines()
	default:
		if a != (store.Anchor{}) {
			return validate.Errorf("a comment on the image %s has no lines", doc.ID)
		}
		return nil
	}
}

// EditDraft changes the text of one of Ben's drafts.
func (s *Service) EditDraft(ctx context.Context, id, body string) (*store.Comment, error) {
	if err := validate.Text("comment", body, ThreadLimit); err != nil {
		return nil, err
	}
	var edited *store.Comment
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		edited, err = tx.UpdateComment(ctx, id, func(c *store.Comment) error {
			if c.State != store.CommentDraft {
				return validate.Errorf("%s was sent; only a draft can be edited", id)
			}
			c.Body = body
			return nil
		})
		return err
	})
	return edited, err
}

// DeleteDraft removes one of Ben's drafts.
func (s *Service) DeleteDraft(ctx context.Context, id string) (*store.Comment, error) {
	var deleted *store.Comment
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		c, err := tx.GetComment(ctx, id)
		if err != nil {
			return err
		}
		if c.State != store.CommentDraft {
			return validate.Errorf("%s was sent; only a draft can be deleted", id)
		}
		deleted, err = tx.DeleteComment(ctx, id)
		return err
	})
	return deleted, err
}

// ResolveThread marks one of Ben's sent threads resolved.
func (s *Service) ResolveThread(ctx context.Context, id string) (*store.Comment, error) {
	var resolved *store.Comment
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		root, err := threadRoot(ctx, tx, id)
		if err != nil {
			return err
		}
		if !isOpen(root) {
			return validate.Errorf("thread %s is %s; only an open thread that was sent can be resolved", id, root.State)
		}
		resolved, err = tx.UpdateComment(ctx, id, func(c *store.Comment) error {
			c.State = store.CommentResolved
			return nil
		})
		return err
	})
	return resolved, err
}

// SendComments sends Ben's drafts. An open review card that takes comments
// gets them as his answer to it, as "Send comments" on the card does; with no
// such card they go to the task's agent as a message, delivered once it is
// idle, so he can send comments on any doc whenever he likes.
func (s *Service) SendComments(ctx context.Context, taskID string) (*store.Request, error) {
	open, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestReview})
	if err != nil {
		return nil, err
	}
	if len(open) > 0 {
		card := open[len(open)-1]
		var rv request.Review
		if err := json.Unmarshal(card.Payload, &rv); err != nil {
			return nil, fmt.Errorf("decode %s: %w", card.ID, err)
		}
		if a, ok := rv.CommentsAnswer(); ok {
			answered, _, err := s.Answer(ctx, card.ID, a)
			return answered, err
		}
	}
	return nil, s.messageComments(ctx, taskID)
}

// messageComments queues Ben's drafts for the task's main session and marks
// them sent; the agent answers each in its thread.
func (s *Service) messageComments(ctx context.Context, taskID string) error {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if !t.ClosedAt.IsZero() {
		return validate.Errorf("task %s is closed", taskID)
	}
	var sent int
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		b, err := draftBatch(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if err := markSent(ctx, tx, b.ids, 0); err != nil {
			return err
		}
		sent = len(b.threads)
		return s.Queue(ctx, tx, store.Message{
			TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageComments, Body: docComments(b.threads),
		})
	})
	if err != nil {
		return err
	}
	slog.Info("Ben sent comments without a review card", "task", taskID, "threads", sent)
	s.wakeOutbox()
	return nil
}

// commentBatch is the drafts a "Send comments" answer sends, as the coder
// reads them.
type commentBatch struct {
	ids     []string
	threads []threadText
}

// draftBatch reads the task's drafts.
func draftBatch(ctx context.Context, tx store.Tx, taskID string) (*commentBatch, error) {
	drafts, err := tx.ListComments(ctx, store.CommentFilter{TaskID: taskID, State: store.CommentDraft})
	if err != nil {
		return nil, err
	}
	if len(drafts) == 0 {
		return nil, validate.Errorf("%s has no draft comments to send", taskID)
	}
	docs := map[string]*store.Doc{}
	b := &commentBatch{}
	for _, c := range drafts {
		b.ids = append(b.ids, c.ID)
		if docs[c.DocID] == nil {
			if docs[c.DocID], err = tx.GetDoc(ctx, c.DocID); err != nil {
				return nil, err
			}
		}
		t := threadText{ID: c.ThreadID, Body: c.Body, Reply: !c.Root()}
		if c.Root() {
			t.Place, t.Quote = place(docs[c.DocID], c.Anchor), c.Quote
		}
		b.threads = append(b.threads, t)
	}
	return b, nil
}

// markSent marks the batch's drafts sent, in round when it is one of Ben's.
func markSent(ctx context.Context, tx store.Tx, ids []string, round int) error {
	return moveComments(ctx, tx, ids, store.CommentDraft, store.CommentSent, round)
}

// moveComments moves comments from one state to the next, in round when it
// is one of Ben's.
func moveComments(ctx context.Context, tx store.Tx, ids []string, from, to store.CommentState, round int) error {
	for _, id := range ids {
		_, err := tx.UpdateComment(ctx, id, func(c *store.Comment) error {
			if c.State != from {
				return fmt.Errorf("comment %s is %s, not %s", id, c.State, from)
			}
			c.State = to
			if round > 0 {
				c.Round = round
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// sendComments is a checkpoint card's "Send comments": the drafts go to the
// coder as one message and the loop waits on the coder's replies.
func (s *Service) sendComments(taskID string, round int) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		l, err := tx.GetLoop(ctx, taskID)
		if errors.Is(err, store.ErrNotFound) || (err == nil && l.Phase != store.LoopPhaseBen) {
			return validate.Errorf("%s is not in Ben's review", taskID)
		}
		if err != nil {
			return err
		}
		b, err := draftBatch(ctx, tx, taskID)
		if err != nil {
			return err
		}
		if err := markSent(ctx, tx, b.ids, round); err != nil {
			return err
		}
		l.WaitingOn = store.WaitingOnCoder
		if err := tx.SaveLoop(ctx, l); err != nil {
			return err
		}
		return s.Queue(ctx, tx, store.Message{
			TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageComments, Body: commentsMessage(round, b.threads),
		})
	}
}

// ReplyThread records the coder's reply in one of Ben's threads. Whether the
// turn may end, and what follows, is the turn-end steps' to decide.
func (s *Service) ReplyThread(ctx context.Context, sessionID, threadID, body string) (*store.Comment, error) {
	if err := validate.Text("reply", body, ThreadLimit); err != nil {
		return nil, err
	}
	sess, err := s.liveSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	var reply *store.Comment
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		root, err := threadRoot(ctx, tx, threadID)
		if err != nil {
			return err
		}
		if root.TaskID != sess.TaskID {
			return validate.Errorf("thread %s is not on your task", threadID)
		}
		if root.State == store.CommentDraft {
			return validate.Errorf("thread %s has not been sent", threadID)
		}
		reply, err = tx.CreateComment(ctx, store.Comment{
			TaskID: root.TaskID, DocID: root.DocID, ThreadID: root.ID, Body: body,
			Author: store.AuthorCoder, State: store.CommentSent, Round: root.Round,
		})
		if err != nil {
			return err
		}
		return markAnswered(ctx, tx, root.ID)
	})
	if err != nil {
		return nil, err
	}
	slog.Info("thread replied", "task", reply.TaskID, "thread", threadID, "session", sessionID)
	return reply, nil
}

func threadRoot(ctx context.Context, tx store.Tx, id string) (*store.Comment, error) {
	c, err := tx.GetComment(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, validate.Errorf("there is no thread %s", id)
	}
	if err != nil {
		return nil, err
	}
	if !c.Root() {
		return nil, validate.Errorf("%s is a reply in thread %s, not a thread", id, c.ThreadID)
	}
	return c, nil
}

// isOpen reports whether a thread's root was sent and is not resolved.
func isOpen(root *store.Comment) bool {
	return root.State == store.CommentSent || root.State == store.CommentAnswered
}

// markAnswered marks Ben's sent comments in the thread answered.
func markAnswered(ctx context.Context, tx store.Tx, threadID string) error {
	sent, err := tx.ListComments(ctx, store.CommentFilter{ThreadID: threadID, State: store.CommentSent})
	if err != nil {
		return err
	}
	for _, c := range sent {
		if c.Author != store.AuthorBen {
			continue
		}
		_, err := tx.UpdateComment(ctx, c.ID, func(c *store.Comment) error {
			c.State = store.CommentAnswered
			return nil
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// unanswered lists the task's open threads with a sent comment of Ben's the
// coder has not replied to since, and those comments.
func unanswered(ctx context.Context, tx store.Tx, taskID string) (threads, comments []string, err error) {
	all, err := tx.ListComments(ctx, store.CommentFilter{TaskID: taskID})
	if err != nil {
		return nil, nil, err
	}
	open := map[string]bool{}
	for _, c := range all {
		if c.Root() {
			open[c.ID] = isOpen(&c)
		}
		if !open[c.ThreadID] || c.Author != store.AuthorBen || c.State != store.CommentSent {
			continue
		}
		if !slices.Contains(threads, c.ThreadID) {
			threads = append(threads, c.ThreadID)
		}
		comments = append(comments, c.ID)
	}
	return threads, comments, nil
}

// benRound is the round of Ben's review a comment made now belongs to: the
// open card's, or the last card's.
func benRound(ctx context.Context, tx store.Tx, taskID string) (int, error) {
	n, err := nextBenRound(ctx, tx, taskID)
	return n - 1, err
}

// Thread is one of Ben's threads, its comments oldest first. State is the
// root's, but sent while a later comment of Ben's waits for a reply.
type Thread struct {
	ID       string             `json:"id"`
	DocID    string             `json:"doc_id"`
	Anchor   store.Anchor       `json:"anchor"`
	Quote    string             `json:"quote"`
	Round    int                `json:"round"`
	State    store.CommentState `json:"state"`
	Comments []store.Comment    `json:"comments"`
}

// Threads returns the task's threads, oldest first.
func (s *Service) Threads(ctx context.Context, taskID string) ([]Thread, error) {
	comments, err := s.store.ListComments(ctx, store.CommentFilter{TaskID: taskID})
	if err != nil {
		return nil, err
	}
	threads := []Thread{}
	at := map[string]int{}
	for _, c := range comments {
		if c.Root() {
			at[c.ID] = len(threads)
			threads = append(threads, Thread{ID: c.ID, DocID: c.DocID, Anchor: c.Anchor, Quote: c.Quote, Round: c.Round, State: c.State})
		}
		i, ok := at[c.ThreadID]
		if !ok {
			continue
		}
		threads[i].Comments = append(threads[i].Comments, c)
		if !c.Root() && c.Author == store.AuthorBen && c.State == store.CommentSent && threads[i].State == store.CommentAnswered {
			threads[i].State = store.CommentSent
		}
	}
	return threads, nil
}

// answerWithComments answers a review an agent raised with Ben's drafts. They
// are marked sending first, so they cannot change while they are pasted into
// the agent's session, and go back to drafts if that fails. They are sent
// once the session has them, so the turn that raised the review is not held
// for comments it never got.
func (s *Service) answerWithComments(ctx context.Context, req *store.Request, a request.Answer) (*store.Request, int, error) {
	owner, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return nil, 0, err
	}
	var b *commentBatch
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		var err error
		if b, err = draftBatch(ctx, tx, req.TaskID); err != nil {
			return err
		}
		return moveComments(ctx, tx, b.ids, store.CommentDraft, store.CommentSending, 0)
	})
	if err != nil {
		return nil, 0, err
	}
	body := reviewComments(req.ID, b.threads)
	if owner.Kind == store.TaskKindPlan {
		body += "\n\n" + planBriefLine
	}
	attempts, err := s.send(ctx, req.SessionID, body)
	if err != nil {
		if undo := s.unsend(context.WithoutCancel(ctx), b.ids); undo != nil {
			return nil, 0, fmt.Errorf("deliver the comments on %s: %w (and put them back as drafts: %w)", req.ID, err, undo)
		}
		return nil, 0, fmt.Errorf("deliver the comments on %s (it is still open, and they are drafts again): %w", req.ID, err)
	}
	answer, err := json.Marshal(a)
	if err != nil {
		return nil, attempts, fmt.Errorf("encode answer: %w", err)
	}
	var answered *store.Request
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		now := s.now()
		var err error
		answered, err = tx.UpdateRequest(ctx, req.ID, store.EventRequestAnswered, func(r *store.Request) error {
			r.State = store.RequestAnswered
			r.Answer = answer
			r.AnsweredAt = now
			return nil
		})
		if err != nil {
			return err
		}
		return moveComments(ctx, tx, b.ids, store.CommentSending, store.CommentSent, 0)
	})
	if err != nil {
		return nil, attempts, fmt.Errorf("record the comments on %s, which were delivered: %w", req.ID, err)
	}
	slog.Info("Ben sent comments on a review", "task", req.TaskID, "request", req.ID, "threads", len(b.threads))
	return answered, attempts, nil
}

// unsend puts comments that could not be delivered back as drafts.
func (s *Service) unsend(ctx context.Context, ids []string) error {
	return s.store.InTx(ctx, func(tx store.Tx) error {
		for _, id := range ids {
			_, err := tx.UpdateComment(ctx, id, func(c *store.Comment) error {
				if c.State == store.CommentSending {
					c.State = store.CommentDraft
				}
				return nil
			})
			if err != nil {
				return err
			}
		}
		return nil
	})
}

// RecoverComments puts back as drafts the comments a stopped daemon was
// pasting into a session, so Ben can send them again.
func (s *Service) RecoverComments(ctx context.Context) error {
	return s.store.InTx(ctx, func(tx store.Tx) error {
		sending, err := tx.ListComments(ctx, store.CommentFilter{State: store.CommentSending})
		if err != nil {
			return err
		}
		for _, c := range sending {
			if _, err := tx.UpdateComment(ctx, c.ID, func(c *store.Comment) error {
				c.State = store.CommentDraft
				return nil
			}); err != nil {
				return err
			}
			slog.Info("put back a comment whose sending was interrupted", "task", c.TaskID, "comment", c.ID)
		}
		return nil
	})
}
