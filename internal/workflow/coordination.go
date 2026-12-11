package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

const (
	nudgeCap    = 3
	nudgeWindow = time.Hour
	optionSend  = 1

	MessageNudge store.MessageKind = "nudge"
	MessageNote  store.MessageKind = "note"
)

// CommentsSeen is what one look at a tracked parent's comments found. Viewer
// is the ID of the Linear user the API key belongs to.
type CommentsSeen struct {
	Parent   store.Parent
	Viewer   string
	Comments []linear.IssueComment
}

// CommentsSince is where the next look at a parent's comments starts: its
// cursor, or when it was tracked if that is later, so tracking a parent again
// does not bring back what was said while it was untracked.
func CommentsSince(p store.Parent) time.Time {
	cursor, err := time.Parse(time.RFC3339Nano, p.CommentCursor)
	if err != nil || cursor.Before(p.TrackedAt) {
		return p.TrackedAt
	}
	return cursor
}

type commentVerdict int

const (
	commentIgnored commentVerdict = iota
	commentNudges
	commentNoted
)

// classify says what a comment on taskID's ticket does. postedBy is the task
// hopper posted it for, empty when hopper did not post it; viewer is the
// key's own user.
func classify(c linear.IssueComment, taskID, postedBy, viewer string) commentVerdict {
	switch {
	case postedBy == taskID:
		return commentIgnored
	case postedBy != "":
		return commentNudges
	case c.UserID != "" && c.UserID == viewer:
		return commentNudges
	default:
		return commentNoted
	}
}

// taskComments is what one pass found for one task: comments that nudge its
// agent and comments kept for Ben.
type taskComments struct {
	task   store.Task
	nudges []linear.IssueComment
	others []linear.IssueComment
	capped bool
}

// ApplyComments acts on new comments on a parent's tickets: a nudge to the
// task's agent, or notes and a card for Ben. The parent's cursor moves past
// them in the same transaction, so a comment is acted on once.
func (s *Service) ApplyComments(ctx context.Context, seen CommentsSeen) error {
	s.ingestMu.Lock()
	defer s.ingestMu.Unlock()
	parent, err := s.store.GetParent(ctx, seen.Parent.ID)
	if err != nil {
		return err
	}
	if !parent.Tracked() || len(seen.Comments) == 0 {
		return nil
	}
	tasks, err := s.store.ListTasks(ctx, store.TaskFilter{})
	if err != nil {
		return err
	}
	byTicket := map[string]store.Task{}
	for _, t := range tasks {
		if t.Ticket != "" && t.Stage != store.StageClosed {
			byTicket[t.Ticket] = t
		}
	}
	since := CommentsSince(*parent)
	through := since
	var (
		order []string
		acts  = map[string]*taskComments{}
	)
	for _, c := range seen.Comments {
		if c.CreatedAt.After(through) {
			through = c.CreatedAt
		}
		if !c.CreatedAt.After(since) {
			continue
		}
		t, ok := byTicket[c.Issue]
		if !ok {
			continue
		}
		done, err := s.actedOn(ctx, c.ID)
		if err != nil {
			return err
		}
		if done {
			continue
		}
		postedBy, err := s.postedBy(ctx, c, seen.Viewer)
		if err != nil {
			return err
		}
		verdict := classify(c, t.ID, postedBy, seen.Viewer)
		if verdict == commentIgnored {
			continue
		}
		act := acts[t.ID]
		if act == nil {
			act = &taskComments{task: t}
			acts[t.ID] = act
			order = append(order, t.ID)
		}
		if verdict == commentNudges {
			act.nudges = append(act.nudges, c)
		} else {
			act.others = append(act.others, c)
		}
	}
	for _, id := range order {
		act := acts[id]
		if len(act.nudges) == 0 {
			continue
		}
		recent, err := s.store.ListMessages(ctx, store.MessageFilter{TaskID: id, Kind: MessageNudge, Since: s.now().Add(-nudgeWindow)})
		if err != nil {
			return err
		}
		act.capped = len(recent) >= nudgeCap
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		for _, id := range order {
			if err := s.applyTaskComments(ctx, tx, acts[id]); err != nil {
				return err
			}
		}
		if !through.After(since) {
			return nil
		}
		_, err := tx.UpdateParent(ctx, parent.ID, store.EventParentUpdated, func(p *store.Parent) error {
			p.CommentCursor = through.UTC().Format(time.RFC3339Nano)
			return nil
		})
		return err
	})
	if err != nil {
		return fmt.Errorf("apply comments on %s: %w", parentName(*parent), err)
	}
	return nil
}

// actedOn reports whether a comment was acted on already, as one read under
// another tracked parent may have been.
func (s *Service) actedOn(ctx context.Context, commentID string) (bool, error) {
	_, err := s.store.GetNoteByExternalID(ctx, store.NoteLinear, commentID)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

// holdsTask reports whether an open request holds its task: a card for Linear
// comments hopper held back does not, so the task starts and its finished
// turns raise reviews as if it were not there.
func holdsTask(r store.Request) bool {
	if r.Type != store.RequestQuestion || r.RaisedBy != store.RaisedByDaemon {
		return true
	}
	var q request.Question
	if err := json.Unmarshal(r.Payload, &q); err != nil {
		return true
	}
	return q.Action != request.ActionLinearComment
}

// postedBy is the task a comment was written for: one hopper posted itself,
// or one an agent signed with its session. Only the key's own user can sign,
// so nobody else's comment passes for an agent's.
func (s *Service) postedBy(ctx context.Context, c linear.IssueComment, viewer string) (string, error) {
	p, err := s.store.GetPosted(ctx, c.ID)
	if err == nil {
		return p.TaskID, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return "", err
	}
	session := signature(c.Body)
	if session == "" || c.UserID == "" || c.UserID != viewer {
		return "", nil
	}
	sess, err := s.store.GetSession(ctx, session)
	if errors.Is(err, store.ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return sess.TaskID, nil
}

// signaturePattern is the last line an agent ends its Linear comments with,
// as the hopper skill tells it: "— hopper sess_…", its HOPPER_SESSION. A
// session made before IDs were KSUIDs signs "s-…".
var signaturePattern = regexp.MustCompile(`^(?:—|--)\s*hopper\s+(s-[a-z0-9]+|sess_[0-9A-Za-z]{27})$`)

// signature is the session a comment's last line names, or "".
func signature(body string) string {
	lines := strings.Split(strings.TrimSpace(body), "\n")
	last := strings.Trim(strings.TrimSpace(lines[len(lines)-1]), "_*")
	m := signaturePattern.FindStringSubmatch(strings.TrimSpace(last))
	if m == nil {
		return ""
	}
	return m[1]
}

// applyTaskComments queues one nudge for the pass, unless the task is over
// its nudges for the hour, and otherwise keeps the comments as notes for Ben.
func (s *Service) applyTaskComments(ctx context.Context, tx store.Tx, act *taskComments) error {
	t := act.task
	held := act.others
	if act.capped {
		held = append(held, act.nudges...)
	} else if len(act.nudges) > 0 {
		for _, c := range act.nudges {
			if _, _, err := tx.CreateNote(ctx, linearNote(t, c, store.NoteNudged)); err != nil {
				return err
			}
		}
		err := s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageNudge, Body: nudgeText(t.Ticket)})
		if err != nil {
			return err
		}
	}
	var created []store.Note
	for _, c := range held {
		n, isNew, err := tx.CreateNote(ctx, linearNote(t, c, store.NoteNew))
		if err != nil {
			return err
		}
		if isNew {
			created = append(created, *n)
		}
	}
	if len(created) == 0 {
		return nil
	}
	req, err := linearCommentRequest(t, created, act.capped)
	if err != nil {
		return err
	}
	raised, err := tx.CreateRequest(ctx, *req)
	if err != nil {
		return err
	}
	slog.Info("held Linear comments for Ben", "task", t.ID, "ticket", t.Ticket, "notes", len(created), "request", raised.ID, "capped", act.capped)
	return nil
}

func linearNote(t store.Task, c linear.IssueComment, state store.NoteState) store.Note {
	return store.Note{
		TaskID: t.ID, Source: store.NoteLinear, ExternalID: c.ID,
		Author: c.Author, Body: c.Body, URL: c.URL, State: state,
	}
}

func linearCommentRequest(t store.Task, notes []store.Note, capped bool) (*store.Request, error) {
	q := request.Question{
		Text:    request.QuestionWithin(commentCardText(t.Ticket, notes)),
		Options: []string{"Send to the agent", "Leave it"},
		Context: commentCardContext(t.Ticket, notes, capped),
		Action:  request.ActionLinearComment,
	}
	for _, n := range notes {
		q.Notes = append(q.Notes, n.ID)
	}
	if err := q.Validate(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(&q)
	if err != nil {
		return nil, fmt.Errorf("encode question: %w", err)
	}
	return &store.Request{TaskID: t.ID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByDaemon}, nil
}

// answerLinearComment sends the card's notes that are still new to the agent
// as one message, or dismisses them.
func (s *Service) answerLinearComment(ctx context.Context, req store.Request, option int) error {
	shape, err := request.Decode(req.Type, req.Payload)
	if err != nil {
		return err
	}
	q, ok := shape.(*request.Question)
	if !ok {
		return fmt.Errorf("request %s is not a question", req.ID)
	}
	t, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return err
	}
	state := store.NoteDismissed
	if option == optionSend {
		state = store.NoteSent
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		var sent []store.Note
		for _, id := range q.Notes {
			skip := false
			n, err := tx.UpdateNote(ctx, id, func(n *store.Note) error {
				if n.State != store.NoteNew {
					skip = true
					return nil
				}
				n.State = state
				return nil
			})
			if err != nil {
				return err
			}
			if !skip {
				sent = append(sent, *n)
			}
		}
		if state != store.NoteSent || len(sent) == 0 {
			return nil
		}
		return s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageNote, Body: notesSent(t.Ticket, sent)})
	})
}

func commentAuthors(notes []store.Note) []string {
	var authors []string
	for _, n := range notes {
		name := n.Author
		if name == "" {
			name = "Someone"
		}
		if !slices.Contains(authors, name) {
			authors = append(authors, name)
		}
	}
	return authors
}
