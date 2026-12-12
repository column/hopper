package workflow

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/column/hopper/internal/linear"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const MessageRetro store.MessageKind = "retro"

const (
	// NoteRetroFollowUp is a follow-up a task's retro found, and
	// NoteRetroHopper a finding about hopper itself.
	NoteRetroFollowUp store.NoteSource = "retro_follow_up"
	NoteRetroHopper   store.NoteSource = "retro_hopper"

	// hopperProject is the tracked Linear project, by title, that findings
	// about hopper are filed in.
	hopperProject = "hopper"

	optionFileThem  = "File them"
	optionDontFile  = "Don't file"
	optionSuggestIt = "Suggest it to the plan"

	maxRetroTitle  = 200
	maxRetroDetail = 4000
)

// RetroKind is what a retro item is: a follow-up for the task's parent or a
// finding about hopper.
type RetroKind string

const (
	RetroFollowUp RetroKind = "follow_up"
	RetroHopper   RetroKind = "hopper"
)

// RetroItem is one thing the coder's retro found, as hopper retro records it.
type RetroItem struct {
	SessionID string
	Kind      RetroKind
	Title     string
	Detail    string
}

// retroRoute is where a retro's follow-ups go, said in its prompt.
type retroRoute struct {
	plan   string
	parent string
}

// closeStep raises a close card, returning its ID, or holds it for the
// retro, returning "".
type closeStep func(ctx context.Context, tx store.Tx) (string, error)

func (c closeStep) step() checkpointStep {
	return func(ctx context.Context, tx store.Tx) error {
		_, err := c(ctx, tx)
		return err
	}
}

// closeAfterRetro raises card, the task's close card, once its retro is
// over. The first time the work ends with a live coder, the card is held and
// the coder is asked for the retro; releaseClose raises it after. A card
// made while one is held replaces it. A plan's ticket raises no card: the
// card is held, with or without a retro, and closePlanTickets closes the
// ticket once the retro is over. It reads what the prompt needs before the
// transaction it returns.
func (s *Service) closeAfterRetro(ctx context.Context, t store.Task, card *request.Close) (closeStep, error) {
	raise := func(ctx context.Context, tx store.Tx) (string, error) {
		return createCard(ctx, tx, t.ID, store.RequestClose, card)
	}
	if t.Kind != store.TaskKindTask {
		return raise, nil
	}
	if err := card.Validate(); err != nil {
		return nil, fmt.Errorf("hold the close card of %s: %w", t.ID, err)
	}
	payload, err := json.Marshal(card)
	if err != nil {
		return nil, fmt.Errorf("encode the close card: %w", err)
	}
	route, err := s.retroRoute(ctx, t)
	if err != nil {
		return nil, err
	}
	prompt := retroMessage(s.ticketFor(ctx, t), route)
	plan, err := s.store.PlanFor(ctx, t.ID)
	if err != nil {
		return nil, err
	}
	inPlan := plan != ""
	return func(ctx context.Context, tx store.Tx) (string, error) {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return "", err
		}
		held := cur.HeldClose != "" || cur.Retro == store.RetroAsked || inPlan
		if !held && cur.Retro == "" {
			if held, err = hasLiveCoder(ctx, tx, t.ID); err != nil {
				return "", err
			}
		}
		if !held {
			return raise(ctx, tx)
		}
		ask := cur.Retro == ""
		if ask && inPlan {
			if ask, err = hasLiveCoder(ctx, tx, t.ID); err != nil {
				return "", err
			}
		}
		if _, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.HeldClose = string(payload)
			if ask {
				t.Retro = store.RetroAsked
			}
			return nil
		}); err != nil {
			return "", err
		}
		if !ask {
			if inPlan {
				s.WakePlans()
			}
			return "", nil
		}
		slog.Info("asked the coder for its retro; the close card waits for it", "task", t.ID)
		return "", s.Queue(ctx, tx, store.Message{TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageRetro, Body: prompt})
	}, nil
}

func hasLiveCoder(ctx context.Context, tx store.Tx, taskID string) (bool, error) {
	sessions, err := tx.ListSessions(ctx, store.SessionFilter{TaskID: taskID})
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(sessions, func(sess store.Session) bool { return sess.Role == store.SessionRoleMain }), nil
}

// retroRoute reads where the task's follow-ups go: to its plan's agent, or
// on a card under its parent.
func (s *Service) retroRoute(ctx context.Context, t store.Task) (retroRoute, error) {
	pl, err := s.planOf(ctx, t)
	if err != nil {
		return retroRoute{}, err
	}
	if pl != nil {
		return retroRoute{plan: pl.Ticket}, nil
	}
	if t.ParentID == "" {
		return retroRoute{}, nil
	}
	p, err := s.store.GetParent(ctx, t.ParentID)
	if errors.Is(err, store.ErrNotFound) {
		return retroRoute{}, nil
	}
	if err != nil {
		return retroRoute{}, err
	}
	if p.Ticket != "" {
		return retroRoute{parent: p.Ticket}, nil
	}
	return retroRoute{parent: p.Title}, nil
}

// retroEnded ends the retro once the turn its prompt started is over: it
// raises a card for each kind of item the retro recorded, whole, and the
// close card it held when there are none. A plan's ticket raises neither:
// closePlanTickets files its findings and closes it. It never handles the turn: what
// else follows it still runs.
func (s *Service) retroEnded(ctx context.Context, sess *store.Session) (bool, error) {
	if sess.Role != store.SessionRoleMain {
		return false, nil
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil || t.Retro != store.RetroAsked {
		return false, err
	}
	pending, err := s.store.ListMessages(ctx, store.MessageFilter{
		TaskID: t.ID, Role: store.SessionRoleMain, Kind: MessageRetro, State: store.MessagePending,
	})
	if err != nil {
		return false, err
	}
	for _, m := range pending {
		if !s.startedTurn(m.ID, sess) {
			return false, nil
		}
	}
	route, err := s.retroRoute(ctx, *t)
	if err != nil {
		return false, err
	}
	plan, err := s.store.PlanFor(ctx, t.ID)
	if err != nil {
		return false, err
	}
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil || cur.Retro != store.RetroAsked {
			return err
		}
		if _, err := tx.UpdateTask(ctx, t.ID, func(t *store.Task) error {
			t.Retro = store.RetroDone
			return nil
		}); err != nil {
			return err
		}
		if plan != "" {
			return nil
		}
		if err := raiseRetroCards(ctx, tx, *cur, route); err != nil {
			return err
		}
		return releaseClose(ctx, tx, t.ID, "")
	})
	if err != nil {
		return false, err
	}
	slog.Info("the retro's turn ended", "task", t.ID, "session", sess.ID)
	s.WakePlans()
	return false, nil
}

// raiseRetroCards raises one card for the retro's follow-ups and one for its
// findings about hopper, each with every item of its kind the retro
// recorded.
func raiseRetroCards(ctx context.Context, tx store.Tx, t store.Task, route retroRoute) error {
	notes, err := tx.ListNotes(ctx, t.ID)
	if err != nil {
		return err
	}
	byKind := map[store.NoteSource][]store.Note{}
	for _, n := range notes {
		if n.State == store.NoteNew && (n.Source == NoteRetroFollowUp || n.Source == NoteRetroHopper) {
			byKind[n.Source] = append(byKind[n.Source], n)
		}
	}
	if items := byKind[NoteRetroFollowUp]; len(items) > 0 {
		q := followUpsCard(t, route.parent, items)
		if err := raiseCard(t.ID, store.RequestQuestion, &q)(ctx, tx); err != nil {
			return err
		}
	}
	if items := byKind[NoteRetroHopper]; len(items) > 0 {
		q := hopperFindingsCard(t, items)
		if err := raiseCard(t.ID, store.RequestQuestion, &q)(ctx, tx); err != nil {
			return err
		}
	}
	return nil
}

// releaseClose raises the close card the task holds, once its retro is over
// and every card the retro raised is decided; answering is a retro card
// being answered now, which counts as decided.
func releaseClose(ctx context.Context, tx store.Tx, taskID, answering string) error {
	t, err := tx.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if t.HeldClose == "" || t.Retro != store.RetroDone || t.Stage == store.StageClosed {
		return nil
	}
	if hold, err := checksHoldClose(ctx, tx, taskID); err != nil || hold {
		// The last check due at the deploy to pass raises it.
		return err
	}
	if plan, err := tx.PlanFor(ctx, taskID); err != nil || plan != "" {
		// closePlanTickets closes a plan's ticket without a card.
		return err
	}
	open, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestQuestion})
	if err != nil {
		return err
	}
	for _, r := range open {
		if q, err := questionOf(r); err == nil && isRetroAction(q.Action) && r.ID != answering {
			return nil
		}
	}
	var card request.Close
	if err := json.Unmarshal([]byte(t.HeldClose), &card); err != nil {
		return fmt.Errorf("read the close card %s held: %w", taskID, err)
	}
	if _, err := tx.UpdateTask(ctx, taskID, func(t *store.Task) error {
		t.HeldClose = ""
		return nil
	}); err != nil {
		return err
	}
	return raiseCard(taskID, store.RequestClose, &card)(ctx, tx)
}

func isRetroAction(a request.Action) bool {
	return a == request.ActionRetroFollowUps || a == request.ActionRetroHopper
}

// heldCloseKey is the key of the close card the task holds, if any, so the PR
// watcher does not ask for it again.
func heldCloseKey(t store.Task) string {
	var card request.Close
	if t.HeldClose == "" || json.Unmarshal([]byte(t.HeldClose), &card) != nil {
		return ""
	}
	return card.Key
}

// RetroAdded is what became of a retro item: a note on the task, for a card
// or for hopper to file, or a suggestion to the task's plan.
type RetroAdded struct {
	ID string `json:"id"`
	// To says where the item goes, for the coder.
	To string `json:"to"`
}

// AddRetroItem records one thing the coder's retro found as a note on the
// task. The retro's cards are raised from them once its turn ends, so each
// card holds the whole batch and never changes after Ben sees it. A plan's
// ticket raises no cards: its follow-ups become suggestions to the plan, and
// its findings about hopper are filed once the retro ends.
func (s *Service) AddRetroItem(ctx context.Context, it RetroItem) (*RetroAdded, error) {
	it.Title, it.Detail = strings.Join(strings.Fields(it.Title), " "), strings.TrimSpace(it.Detail)
	if err := validate.Text("title", it.Title, maxRetroTitle); err != nil {
		return nil, err
	}
	if err := validate.OptionalText("detail", it.Detail, maxRetroDetail); err != nil {
		return nil, err
	}
	sess, err := s.liveSession(ctx, it.SessionID)
	if err != nil {
		return nil, err
	}
	t, err := s.store.GetTask(ctx, sess.TaskID)
	if err != nil {
		return nil, err
	}
	if sess.Role != store.SessionRoleMain || t.Retro != store.RetroAsked {
		return nil, validate.Errorf("hopper retro is for the retro hopper asks the coder for once its work lands or merges; %s is not in one", t.ID)
	}
	route, err := s.retroRoute(ctx, *t)
	if err != nil {
		return nil, err
	}
	var source store.NoteSource
	to := "on Ben's retro card"
	switch it.Kind {
	case RetroFollowUp:
		switch {
		case route.plan != "":
			sg, err := s.Suggest(ctx, Suggestion{SessionID: it.SessionID, Kind: store.SuggestTicket, What: it.Title,
				Why: cmp.Or(it.Detail, "Found in the retro of "+taskName(*t)+".")})
			if err != nil {
				return nil, err
			}
			return &RetroAdded{ID: sg.ID, To: "a suggestion to the plan " + route.plan}, nil
		case route.parent == "":
			return nil, validate.Errorf("%s has no parent to file follow-ups under; say them in your reply", t.ID)
		}
		source = NoteRetroFollowUp
	case RetroHopper:
		if _, err := s.hopperTarget(ctx); err != nil {
			return nil, err
		}
		source = NoteRetroHopper
		if plan, err := s.store.PlanFor(ctx, t.ID); err != nil {
			return nil, err
		} else if plan != "" {
			to = "filed in the hopper project's Backlog once your retro ends"
		}
	default:
		return nil, validate.Errorf("unknown retro kind %q; use follow-up or hopper", it.Kind)
	}
	n := store.Note{Source: source, ExternalID: retroNoteID(t.ID, it.Title), Author: retroAuthor(source), Body: retroNoteBody(it.Title, it.Detail)}
	n.TaskID = t.ID
	var note *store.Note
	err = s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Retro != store.RetroAsked {
			return validate.Errorf("%s's retro has ended; hopper retro is for the retro's own turn", t.ID)
		}
		note, _, err = tx.CreateNote(ctx, n)
		return err
	})
	if err != nil {
		return nil, err
	}
	slog.Info("a retro found something", "task", t.ID, "kind", it.Kind, "title", it.Title)
	return &RetroAdded{ID: note.ID, To: to}, nil
}

func retroNoteID(taskID, title string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(title)))
	return taskID + ":" + hex.EncodeToString(sum[:6])
}

func retroAuthor(source store.NoteSource) string {
	if source == NoteRetroHopper {
		return "Retro: hopper"
	}
	return "Retro: follow-up"
}

// retroNoteBody is a note's title line, then its detail; retroNoteText reads
// them back.
func retroNoteBody(title, detail string) string {
	if detail == "" {
		return title
	}
	return title + "\n\n" + detail
}

func retroNoteText(body string) (title, detail string) {
	title, detail, _ = strings.Cut(body, "\n\n")
	return title, strings.TrimSpace(detail)
}

func followUpsCard(t store.Task, parent string, shown []store.Note) request.Question {
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("File %s from %s under %s? %s", count(len(shown), "follow-up"), taskName(t), parent, retroTitles(shown))),
		Options: []string{optionFileThem, optionDontFile},
		Context: "From the coder's retro. They go in Backlog, so none starts until you move it to Todo. Each is in Notes.",
		Action:  request.ActionRetroFollowUps,
		Key:     "retro_follow_ups",
		Notes:   noteIDs(shown),
	}
}

// retroSuggestedCard is the card a plan ticket's retro follow-up would have
// raised, recorded answered by auto: it went to the plan as sg.
func retroSuggestedCard(t store.Task, plan string, sg store.PlanSuggestion) request.Question {
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("Suggest %s from %s's retro to the plan %s? %s", suggestionNoun(sg), taskName(t), plan, sg.What)),
		Options: []string{optionSuggestIt, optionDontFile},
		Context: "From the coder's retro. The plan's agent decides it with Ben, as " + sg.ID + ".",
		Action:  request.ActionRetroFollowUps,
		Key:     "retro_suggestion:" + sg.ID,
	}
}

func hopperFindingsCard(t store.Task, shown []store.Note) request.Question {
	return request.Question{
		Text:    request.QuestionWithin(fmt.Sprintf("File %s about hopper from %s? %s", count(len(shown), "finding"), taskName(t), retroTitles(shown))),
		Options: []string{optionFileThem, optionDontFile},
		Context: "From the coder's retro. They go in Backlog in the hopper project. Each is in Notes.",
		Action:  request.ActionRetroHopper,
		Key:     "retro_hopper",
		Notes:   noteIDs(shown),
	}
}

func count(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

func taskName(t store.Task) string {
	if t.Ticket != "" {
		return t.Ticket
	}
	return t.ID
}

func retroTitles(notes []store.Note) string {
	titles := make([]string, len(notes))
	for i, n := range notes {
		titles[i], _ = retroNoteText(n.Body)
	}
	return strings.Join(titles, "; ")
}

// answerRetro files the card's items in Linear on File them, each in Backlog
// and recorded as sent with its issue's link as soon as it is filed, so an
// answer tried again after a failure files only the rest. Don't file
// dismisses them. The answer is recorded in the same transaction that raises
// the close card the task holds, once no other retro card is open, so two
// answers at once cannot each wait on the other.
func (s *Service) answerRetro(ctx context.Context, req store.Request, a request.Answer) (*store.Request, error) {
	q, err := questionOf(req)
	if err != nil {
		return nil, err
	}
	if chosen(q, a.Option) == optionFileThem {
		if err := s.fileRetro(ctx, req.TaskID, q); err != nil {
			return nil, fmt.Errorf("act on the answer to %s (it is still open): %w", req.ID, err)
		}
	}
	answered, err := s.recordAnswer(ctx, req.ID, a, func(ctx context.Context, tx store.Tx) error {
		if _, err := settleNotes(ctx, tx, q.Notes, store.NoteDismissed); err != nil {
			return err
		}
		return releaseClose(ctx, tx, req.TaskID, req.ID)
	})
	if err == nil {
		s.WakePlans()
	}
	return answered, err
}

func (s *Service) fileRetro(ctx context.Context, taskID string, q *request.Question) error {
	if s.linear == nil {
		return errNoLinear
	}
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	target, err := s.retroTarget(ctx, *t, q.Action)
	if err != nil {
		return err
	}
	notes, err := s.store.ListNotes(ctx, store.NoteFilter{TaskID: taskID, State: store.NoteNew})
	if err != nil {
		return err
	}
	for _, n := range notes {
		if !slices.Contains(q.Notes, n.ID) {
			continue
		}
		title, detail := retroNoteText(n.Body)
		issue := target
		issue.Title = title
		issue.Description = strings.TrimSpace(detail + "\n\nFound in the retro of " + taskName(*t) + ".")
		created, err := s.createIssue(ctx, issue)
		if err != nil {
			return fmt.Errorf("file %q: %w", title, err)
		}
		if err := s.store.InTx(ctx, func(tx store.Tx) error {
			_, err := tx.UpdateNote(ctx, n.ID, func(n *store.Note) error {
				n.State, n.URL = store.NoteSent, created.URL
				return nil
			})
			return err
		}); err != nil {
			return fmt.Errorf("record %s, which was filed: %w", created.Identifier, err)
		}
		slog.Info("filed a retro item", "task", taskID, "issue", created.Identifier, "action", q.Action)
	}
	return nil
}

// retroTarget is where a retro card's items are filed: in Backlog, under the
// task's parent with its repo's label, or in the hopper project.
func (s *Service) retroTarget(ctx context.Context, t store.Task, action request.Action) (linear.NewIssue, error) {
	if action == request.ActionRetroHopper {
		return s.hopperTarget(ctx)
	}
	p, err := s.store.GetParent(ctx, t.ParentID)
	if err != nil {
		return linear.NewIssue{}, fmt.Errorf("the parent of %s: %w", t.ID, err)
	}
	_, label, err := s.ticketRepo(t.Repo)
	if err != nil {
		return linear.NewIssue{}, err
	}
	n := linear.NewIssue{State: linear.Backlog, Label: label}
	if p.Kind == store.ParentProject {
		n.Project = p.LinearID
	} else {
		n.Parent = p.Ticket
	}
	return n, nil
}

// hopperTarget is the tracked hopper project, with the hopper repo's label
// when the config has that repo.
func (s *Service) hopperTarget(ctx context.Context) (linear.NewIssue, error) {
	parents, err := s.store.ListParents(ctx, store.ParentFilter{})
	if err != nil {
		return linear.NewIssue{}, err
	}
	p, ok := findParent(parents, hopperProject)
	if !ok || p.Kind != store.ParentProject {
		return linear.NewIssue{}, validate.Errorf("the Linear project %q is not tracked, so findings about hopper have nowhere to go; say them in your reply", hopperProject)
	}
	n := linear.NewIssue{State: linear.Backlog, Project: p.LinearID}
	if _, ok := s.config().Repo(hopperProject); ok {
		if _, n.Label, err = s.ticketRepo(hopperProject); err != nil {
			return linear.NewIssue{}, err
		}
	}
	return n, nil
}
