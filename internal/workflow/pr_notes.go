package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	"github.com/column/hopper/internal/git"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	MessagePRComments store.MessageKind = "pr_comments"
	MessageRebase     store.MessageKind = "rebase"

	// NoteRerun is a failing check Ben chose to rerun on the laptop.
	NoteRerun store.NoteState = "rerun"

	optionSendChecks   = "Send the failing checks to the coder"
	optionRerunChecks  = "Rerun them on the laptop"
	optionSendComments = "Send the comments to the coder"
	optionRebaseAgain  = "Send the coder to rebase again"
	optionLeaveIt      = "Leave it"

	// noteBodyLimit keeps one long comment from crowding out the others.
	noteBodyLimit = 4000
)

// commentNotes are a note for each comment on the PR. A quiet comment's note
// is for information and joins no card.
func commentNotes(now pr.Status) []store.Note {
	notes := make([]store.Note, 0, len(now.Comments))
	for _, c := range now.Comments {
		body := strings.TrimSpace(c.Body)
		if c.Path != "" {
			body = c.Path + ": " + body
		}
		n := store.Note{Source: store.NotePRComments, ExternalID: c.ID, Author: c.Author, Body: clip(body, noteBodyLimit), URL: c.URL}
		if c.Quiet {
			n.State = store.NoteInfo
		}
		notes = append(notes, n)
	}
	return notes
}

// checkNotes are a note for each failing check, by the app that ran it.
func checkNotes(now pr.Status) []store.Note {
	notes := make([]store.Note, 0, len(now.Failing))
	for _, c := range now.Failing {
		notes = append(notes, store.Note{Source: store.NoteCIFailed, ExternalID: c.ID, Author: c.App, Body: c.Name, URL: c.URL})
	}
	return notes
}

func ciFailedCard(number int, key string, shown []store.Note) request.Question {
	// Rerun comes last: it appears when a rerunnable check joins the card,
	// and the options before it keep their numbers.
	options := []string{optionSendChecks, optionLeaveIt}
	checks := notedChecks(shown)
	reruns, left := pr.Reruns(checks)
	context := "Failing: " + checkNames(checks) + "."
	if len(reruns) > 0 {
		options = append(options, optionRerunChecks)
		if len(left) > 0 {
			context += " The laptop cannot rerun " + strings.Join(left, ", ") + "."
		}
	}
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("CI failed on PR #%d. Send the failing checks to the coder?", number)),
		Options: options,
		Context: request.ContextWithin(context),
		Action:  request.ActionCIFailed,
		Key:     key,
		Notes:   noteIDs(shown),
	}
}

func notedChecks(notes []store.Note) []pr.Check {
	checks := make([]pr.Check, 0, len(notes))
	for _, n := range notes {
		checks = append(checks, pr.Check{ID: n.ExternalID, Name: n.Body, URL: n.URL, App: n.Author})
	}
	return checks
}

func clip(s string, limit int) string {
	if runes := []rune(s); len(runes) > limit {
		return string(runes[:limit-1]) + "…"
	}
	return s
}

// chosen is the text of the option Ben picked.
func chosen(q *request.Question, option int) string {
	if option < 1 || option > len(q.Options) {
		return ""
	}
	return q.Options[option-1]
}

func questionOf(req store.Request) (*request.Question, error) {
	shape, err := request.Decode(req.Type, req.Payload)
	if err != nil {
		return nil, err
	}
	q, ok := shape.(*request.Question)
	if !ok {
		return nil, fmt.Errorf("request %s is not a question", req.ID)
	}
	return q, nil
}

// answerNoteCard acts on Ben's answer to a pr_comments or ci_failed card and
// records it in one transaction, reading the card as it stands then: a note
// the GitHub poll joined after the page showed the card is settled with the
// rest rather than left new on a closed card. Options keep their positions as
// notes join, so the number Ben picked means what the page showed.
func (s *Service) answerNoteCard(ctx context.Context, req store.Request, action request.Action, a request.Answer) (*store.Request, error) {
	t, err := s.store.GetTask(ctx, req.TaskID)
	if err != nil {
		return nil, err
	}
	repo, _ := s.PRRepoOf(*t)
	var raised []*store.Request
	answered, err := s.recordAnswer(ctx, req.ID, a, func(ctx context.Context, tx store.Tx) error {
		cur, err := tx.GetRequest(ctx, req.ID)
		if err != nil {
			return err
		}
		q, err := questionOf(*cur)
		if err != nil {
			return err
		}
		p, err := tx.GetPR(ctx, req.TaskID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		if action == request.ActionPRComments {
			return s.settlePRComments(ctx, tx, req.TaskID, p, q, a.Option)
		}
		raised, err = s.settleCIFailed(ctx, tx, req.TaskID, p, repo.GitHub, q, a.Option)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("act on the answer to %s (it is still open): %w", req.ID, err)
	}
	for _, r := range raised {
		slog.Info("raised a CI rerun on the laptop", "task", req.TaskID, "run", r.ID)
	}
	return answered, nil
}

// SettlePRComments is Ben, on the task's page, sending its new PR comments to
// the coder in one message, or dismissing them. It closes a PR comments card
// raised before they moved to the page. It returns how many it settled.
func (s *Service) SettlePRComments(ctx context.Context, taskID string, send bool) (int, error) {
	if _, err := s.store.GetTask(ctx, taskID); err != nil {
		return 0, err
	}
	var settled int
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		all, err := tx.ListNotes(ctx, taskID)
		if err != nil {
			return err
		}
		var ids []string
		for _, n := range all {
			if n.Source == store.NotePRComments && n.State == store.NoteNew {
				ids = append(ids, n.ID)
			}
		}
		if len(ids) == 0 {
			return validate.Errorf("task %s has no new PR comments", taskID)
		}
		state := store.NoteDismissed
		if send {
			state = store.NoteSent
		}
		done, err := settleNotes(ctx, tx, ids, state)
		if err != nil {
			return err
		}
		settled = len(done)
		if open, _, err := openNoteCard(ctx, tx, taskID, request.ActionPRComments); err != nil {
			return err
		} else if open != nil {
			if err := cancelRequest(ctx, tx, open.ID); err != nil {
				return err
			}
		}
		if !send {
			return nil
		}
		p, err := tx.GetPR(ctx, taskID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessagePRComments, Body: prCommentsMessage(p, done, "Ben")})
	})
	if err != nil {
		return 0, fmt.Errorf("settle PR comments on %s: %w", taskID, err)
	}
	if send {
		s.wakeOutbox()
	}
	slog.Info("Ben settled PR comments", "task", taskID, "send", send, "count", settled)
	return settled, nil
}

// prCommentsCard is the question that sends PR comments to the coder.
func prCommentsCard(number int, key string, notes []store.Note) request.Question {
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("New comments on PR #%d. Send them to the coder?", number)),
		Options: []string{optionSendComments, optionLeaveIt},
		Action:  request.ActionPRComments,
		Key:     key,
		Notes:   noteIDs(notes),
	}
}

// autoSendComments records the PR's comments as notes and sends the new
// ones to the coder without Ben, as a plan's ticket does: a pr_comments card
// answered by auto records it, and the notes show on the page as sent.
func (s *Service) autoSendComments(taskID string, number int, head string, notes []store.Note) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		var created []store.Note
		for _, n := range notes {
			n.TaskID = taskID
			note, isNew, err := tx.CreateNote(ctx, n)
			if err != nil {
				return err
			}
			if isNew && note.State == store.NoteNew {
				created = append(created, *note)
			}
		}
		if len(created) == 0 {
			return nil
		}
		q := prCommentsCard(number, "pr_comments:"+head, created)
		if _, err := s.createAnswered(ctx, tx, taskID, store.RequestQuestion, &q, request.Answer{Option: 1}); err != nil {
			return err
		}
		sent, err := settleNotes(ctx, tx, q.Notes, store.NoteSent)
		if err != nil || len(sent) == 0 {
			return err
		}
		p, err := tx.GetPR(ctx, taskID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		slog.Info("sent a plan ticket's PR comments to the coder", "task", taskID, "pr", number, "count", len(sent))
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessagePRComments,
			Body: prCommentsMessage(p, sent, "hopper")})
	}
}

// settlePRComments queues the card's comments for the coder in one message,
// or dismisses them.
func (s *Service) settlePRComments(ctx context.Context, tx store.Tx, taskID string, p *store.PR, q *request.Question, option int) error {
	if chosen(q, option) != optionSendComments {
		_, err := settleNotes(ctx, tx, q.Notes, store.NoteDismissed)
		return err
	}
	sent, err := settleNotes(ctx, tx, q.Notes, store.NoteSent)
	if err != nil || len(sent) == 0 {
		return err
	}
	return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessagePRComments, Body: prCommentsMessage(p, sent, "Ben")})
}

// settleCIFailed queues the failing checks for the coder, raises runs on the
// laptop that rerun them, or dismisses them.
func (s *Service) settleCIFailed(
	ctx context.Context,
	tx store.Tx,
	taskID string,
	p *store.PR,
	repo string,
	q *request.Question,
	option int,
) ([]*store.Request, error) {
	pick := chosen(q, option)
	if pick != optionLeaveIt && (p == nil || p.CI != string(pr.CIFailing) || q.Key != pr.CIFailedKey(p.HeadSHA)) {
		return nil, fmt.Errorf("%w: CI is no longer failing at the head this question is about; nothing was done, "+
			"and the next look at GitHub retires the question", validate.ErrInvalid)
	}
	switch pick {
	case optionSendChecks:
		sent, err := settleNotes(ctx, tx, q.Notes, store.NoteSent)
		if err != nil {
			return nil, err
		}
		return nil, s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageCIFailed, Body: ciFailedMessage(*p, sent)})
	case optionRerunChecks:
		if repo == "" {
			return nil, fmt.Errorf("%w: the task's repo names no GitHub repo to rerun checks in", validate.ErrInvalid)
		}
		shown, err := notesByID(ctx, tx, taskID, q.Notes)
		if err != nil {
			return nil, err
		}
		var rerunIDs, leftIDs []string
		for _, n := range shown {
			if _, ok := pr.RerunOf(n.Author, n.URL); ok {
				rerunIDs = append(rerunIDs, n.ID)
			} else {
				leftIDs = append(leftIDs, n.ID)
			}
		}
		reruns, err := rerunRequests(*p, repo, notedChecks(shown))
		if err != nil {
			return nil, err
		}
		if _, err := settleNotes(ctx, tx, rerunIDs, NoteRerun); err != nil {
			return nil, err
		}
		if _, err := settleNotes(ctx, tx, leftIDs, store.NoteDismissed); err != nil {
			return nil, err
		}
		raised := make([]*store.Request, 0, len(reruns))
		for _, r := range reruns {
			req, err := raiseDaemonRun(ctx, tx, taskID, r)
			if err != nil {
				return nil, err
			}
			raised = append(raised, req)
		}
		return raised, nil
	}
	_, err := settleNotes(ctx, tx, q.Notes, store.NoteDismissed)
	return nil, err
}

// rerunRequests are runs on the laptop that rerun the checks: gh run rerun
// --failed for each GitHub Actions run, and for each Depot workflow a lookup
// of its run then depot ci retry --failed. A run holds at most run.MaxSteps
// steps, so many reruns are split across runs rather than dropped.
func rerunRequests(p store.PR, repo string, checks []pr.Check) ([]run.Request, error) {
	reruns, left := pr.Reruns(checks)
	if len(reruns) == 0 {
		return nil, fmt.Errorf("%w: hopper cannot rerun %s from the laptop", validate.ErrInvalid, strings.Join(left, ", "))
	}
	next := func() run.Request {
		return run.Request{
			Site: run.SiteLaptop,
			Summary: clip(fmt.Sprintf("Rerun the failed checks on PR #%d. CI failed at %.12s: %s.", p.Number, p.HeadSHA, checkNames(checks)),
				run.SummaryLimit),
		}
	}
	out := []run.Request{next()}
	depots := 0
	for _, rr := range reruns {
		cur := &out[len(out)-1]
		if len(cur.Steps)+rr.Steps() > run.MaxSteps {
			out = append(out, next())
			cur, depots = &out[len(out)-1], 0
		}
		switch rr.Tool {
		case pr.RerunGH:
			cur.Steps = append(cur.Steps, run.Step{Title: clip("Rerun GitHub Actions run "+rr.Run, run.TitleLimit), Tool: run.ToolGH,
				Target: run.Target{Repo: repo}, Args: run.Args{"run", "rerun", rr.Run, "--failed"}})
		case pr.RerunDepot:
			depots++
			capture := fmt.Sprintf("run_%d", depots)
			cur.Steps = append(cur.Steps,
				run.Step{Title: clip("Find the Depot run of "+rr.Workflow, run.TitleLimit), Tool: run.ToolDepot, Target: run.Target{Org: rr.Org},
					Args: run.Args{"ci", "workflow", "show", rr.Workflow, "--output", "json"}, Capture: map[string]string{capture: ".run.run_id"}},
				run.Step{Title: clip("Rerun the failed Depot jobs of "+rr.Workflow, run.TitleLimit), Tool: run.ToolDepot, Target: run.Target{Org: rr.Org},
					Args: run.Args{"ci", "retry", "{{" + capture + "}}", "--failed", "--workflow", rr.Workflow}},
			)
		}
	}
	return out, nil
}

// raiseDaemonRun raises a run the daemon asks for, in tx. No session raised
// it, so its result goes nowhere but `hopper runs` and the page.
func raiseDaemonRun(ctx context.Context, tx store.Tx, taskID string, r run.Request) (*store.Request, error) {
	commands, err := r.Compose()
	if err != nil {
		return nil, err
	}
	runs := make([]store.Run, len(r.Steps))
	for i, step := range r.Steps {
		target, err := json.Marshal(step.Target)
		if err != nil {
			return nil, fmt.Errorf("encode step %d target: %w", i+1, err)
		}
		runs[i] = store.Run{Step: i + 1, Site: string(r.Site), Tool: string(step.Tool), Target: target, Argv: commands[i].Argv}
	}
	payload, err := json.Marshal(&request.Run{Request: r})
	if err != nil {
		return nil, fmt.Errorf("encode run: %w", err)
	}
	return tx.CreateRequest(ctx, store.Request{TaskID: taskID, Type: store.RequestRun, Payload: payload, RaisedBy: store.RaisedByDaemon}, runs...)
}

// sendRebase queues the coder one rebase message for the head, and records
// the head so it is sent once.
func (s *Service) sendRebase(taskID string, number int, head string) checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		if err := tx.RecordRebase(ctx, taskID, head); err != nil {
			return err
		}
		slog.Info("sent the coder to rebase a PR in conflict", "task", taskID, "pr", number, "head", head)
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageRebase, Body: rebaseMessage(number)})
	}
}

func conflictCard(number int, key string) request.Question {
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("PR #%d is still in conflict after the coder was sent to rebase it.", number)),
		Options: []string{optionRebaseAgain, optionLeaveIt},
		Context: "The coder stopped without moving the branch, so the conflict likely needs a decision; its last message says which.",
		Action:  request.ActionConflict,
		Key:     key,
	}
}

// answerConflict sends the coder to rebase again.
func (s *Service) answerConflict(ctx context.Context, req store.Request, option int) error {
	q, err := questionOf(req)
	if err != nil {
		return err
	}
	if chosen(q, option) != optionRebaseAgain {
		return nil
	}
	p, err := s.store.GetPR(ctx, req.TaskID)
	if err != nil {
		return err
	}
	return s.store.InTx(ctx, func(tx store.Tx) error {
		return s.Queue(ctx, tx, store.Message{TaskID: req.TaskID, Role: store.SessionRoleMain, Kind: MessageRebase, Body: rebaseMessage(p.Number)})
	})
}

// localHead is the commit the task's worktree is at, or "" when it cannot
// be read.
func localHead(ctx context.Context, worktree string) string {
	if worktree == "" {
		return ""
	}
	head, err := git.Output(ctx, worktree, "rev-parse", "HEAD")
	if err != nil {
		slog.Warn("read the worktree's head", "worktree", worktree, "err", err)
		return ""
	}
	return strings.TrimSpace(head)
}

// notesOfCard are the IDs of the notes a PR card shows.
func notesOfCard(r store.Request) []string {
	var q request.Question
	if r.Type != store.RequestQuestion || json.Unmarshal(r.Payload, &q) != nil {
		return nil
	}
	return q.Notes
}
