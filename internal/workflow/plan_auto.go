package workflow

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const MessagePlanAuto store.MessageKind = "plan_auto"

// decidedByBen and decidedByPlanner say who approved a revision, on its
// suggestions and in the changelog.
const (
	decidedByBen     = "ben"
	decidedByPlanner = "planner"
)

var decisionPattern = regexp.MustCompile(`^D-[0-9]+$`)

// SuggestionVerdict is what a revision makes of one suggestion, and why.
type SuggestionVerdict struct {
	ID      string        `json:"id"`
	Verdict store.Verdict `json:"verdict"`
	Reason  string        `json:"reason"`
}

// checkRevision checks what a revision decides: every verdict has a reason
// and names a suggestion once, every decision it changes is a D-n, and it
// folds the verdicts into Answers.
func checkRevision(c *ReadyCall) error {
	if c.Stage != request.StageRevision {
		if len(c.Verdicts) > 0 || len(c.ChangesDecisions) > 0 {
			return validate.Errorf("--accept, --reject and --changes-decision are for a revision")
		}
		return nil
	}
	seen := map[string]bool{}
	for i, v := range c.Verdicts {
		v.ID, v.Reason = strings.TrimSpace(v.ID), strings.TrimSpace(v.Reason)
		if v.Verdict != store.VerdictAccepted && v.Verdict != store.VerdictRejected {
			return validate.Errorf("verdict %q is neither accepted nor rejected", v.Verdict)
		}
		if err := validate.Text("the reason for "+v.ID, v.Reason, maxReasonLength); err != nil {
			return validate.Errorf("%v; write it as --%s %s=\"why\"", err, strings.TrimSuffix(string(v.Verdict), "ed"), v.ID)
		}
		if seen[v.ID] {
			return validate.Errorf("%s is accepted or rejected twice", v.ID)
		}
		seen[v.ID] = true
		c.Verdicts[i] = v
		if !slices.Contains(c.Answers, v.ID) {
			c.Answers = append(c.Answers, v.ID)
		}
	}
	for i, d := range c.ChangesDecisions {
		d = strings.ToUpper(strings.TrimSpace(d))
		if !decisionPattern.MatchString(d) {
			return validate.Errorf("%q is not a decision such as D-2", d)
		}
		c.ChangesDecisions[i] = d
	}
	return nil
}

func (c ReadyCall) verdictOf(id string) (SuggestionVerdict, bool) {
	i := slices.IndexFunc(c.Verdicts, func(v SuggestionVerdict) bool { return v.ID == id })
	if i < 0 {
		return SuggestionVerdict{}, false
	}
	return c.Verdicts[i], true
}

// decidesItself reports whether the planner decides this revision without
// Ben: the plan is in auto mode, no revision card waits on him, and the
// revision keeps every recorded D-n decision as the approved plan doc has
// it. Decisions it changes, whether the planner said so or hopper found
// them, go to Ben on a card. In auto mode every suggestion it decides needs
// a verdict and its reason, since that is all Ben has to check its
// judgement by.
func (s *Service) decidesItself(ctx context.Context, t store.Task, c *ReadyCall) (bool, error) {
	if c.Stage != request.StageRevision {
		return false, nil
	}
	p, err := s.store.GetPlan(ctx, t.ID)
	if err != nil || !p.Auto {
		return false, err
	}
	if len(c.ChangesDecisions) == 0 {
		for _, id := range c.Answers {
			if _, ok := c.verdictOf(id); !ok {
				return false, validate.Errorf("auto mode is on: give %s a verdict and its reason, --accept %s=\"why\" or --reject %s=\"why\"", id, id, id)
			}
		}
	}
	cards, err := s.store.ListRequests(ctx, store.RequestFilter{TaskID: t.ID, Type: store.RequestReview})
	if err != nil {
		return false, err
	}
	if id := openRevisionCard(cards); id != "" {
		if len(c.ChangesDecisions) > 0 {
			return false, nil
		}
		return false, validate.Errorf("Ben's revision card %s is still open; auto mode decides nothing until he answers it. To bring more to him now, raise one revision that includes it and the new suggestions, with --changes-decision", id)
	}
	changed, err := s.decisionChanges(ctx, p.DocID, c.DocID)
	if err != nil {
		return false, err
	}
	for _, d := range changed {
		if !slices.Contains(c.ChangesDecisions, d) {
			c.ChangesDecisions = append(c.ChangesDecisions, d)
		}
	}
	c.approvedDocID = p.DocID
	return len(c.ChangesDecisions) == 0, nil
}

// openRevisionCard is the revision card among cards still waiting on Ben,
// or empty.
func openRevisionCard(cards []store.Request) string {
	for _, r := range cards {
		var rv request.Review
		if r.State == store.RequestOpen && json.Unmarshal(r.Payload, &rv) == nil && rv.Stage == request.StageRevision {
			return r.ID
		}
	}
	return ""
}

// decisionLine starts a recorded decision: a line, list item, heading or
// table row that begins with its D-n.
var decisionLine = regexp.MustCompile(`^\s*(?:[-*+]\s+|[0-9]+\.\s+|#{1,6}\s+|\|\s*)?(?:\*\*|__)?(D-[0-9]+)\b`)

// recordedDecisions is each D-n a plan doc records, with its text: the line
// that starts with it and everything after, blank lines included, up to the
// next decision or the next heading that ends it. A decision under a heading
// keeps its subheadings and ends at a heading of its level or above; any
// other ends at any heading. A D-n recorded twice keeps both texts.
func recordedDecisions(doc string) map[string]string {
	out := map[string]string{}
	cur, curLevel := "", 0
	for line := range strings.Lines(doc) {
		line = strings.Join(strings.Fields(line), " ")
		if m := decisionLine.FindStringSubmatch(line); m != nil {
			cur, curLevel = m[1], headingLevel(line)
			if out[cur] != "" {
				out[cur] += "\n"
			}
			out[cur] += line
			continue
		}
		if level := headingLevel(line); level > 0 && (curLevel == 0 || level <= curLevel) {
			cur = ""
		}
		if cur != "" && line != "" {
			out[cur] += " " + line
		}
	}
	return out
}

// headingLevel is the level of a Markdown heading line, or 0 for any other.
func headingLevel(line string) int {
	n := len(line) - len(strings.TrimLeft(line, "#"))
	if n == 0 || n > 6 || !strings.HasPrefix(line[n:], " ") {
		return 0
	}
	return n
}

// decisionChanges are the D-n decisions the plan doc docID records that
// differ from those of the approved one: changed, dropped or new. With no
// approved doc to compare, every decision the new doc records counts as
// changed, and one that records none brings the revision to Ben too.
func (s *Service) decisionChanges(ctx context.Context, approvedID, docID string) ([]string, error) {
	now, err := s.docText(ctx, docID)
	if err != nil {
		return nil, err
	}
	was := map[string]string{}
	if approvedID != "" {
		text, err := s.docText(ctx, approvedID)
		if err != nil {
			return nil, err
		}
		was = recordedDecisions(text)
	}
	after := recordedDecisions(now)
	var changed []string
	for d, text := range after {
		if was[d] != text {
			changed = append(changed, d)
		}
	}
	for d := range was {
		if _, ok := after[d]; !ok {
			changed = append(changed, d)
		}
	}
	if approvedID == "" && len(changed) == 0 {
		return nil, validate.Errorf("the plan has no approved plan doc to check the revision's decisions against; raise it for Ben with --changes-decision")
	}
	slices.SortFunc(changed, compareDecisions)
	return changed, nil
}

func compareDecisions(a, b string) int {
	na, _ := strconv.Atoi(strings.TrimPrefix(a, "D-"))
	nb, _ := strconv.Atoi(strings.TrimPrefix(b, "D-"))
	return cmp.Compare(na, nb)
}

func (s *Service) docText(ctx context.Context, docID string) (string, error) {
	doc, err := s.store.GetDoc(ctx, docID)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(doc.Path)
	if err != nil {
		return "", fmt.Errorf("read the plan doc %s: %w", docID, err)
	}
	return string(data), nil
}

// cardSummary is the summary Ben's card shows, led by the D-n decisions a
// revision changes: in auto mode, what brought the card to him.
func cardSummary(c ReadyCall) string {
	if len(c.ChangesDecisions) == 0 {
		return c.Summary
	}
	s := "Changes " + strings.Join(c.ChangesDecisions, ", ") + ": " + c.Summary
	if r := []rune(s); len(r) > maxReasonLength {
		s = string(r[:maxReasonLength-1]) + "…"
	}
	return s
}

// decideRevision is the planner deciding a revision in auto mode: what a
// card's approval would do, without the card. The plan takes the doc's new
// version, its suggestions are decided with their verdicts in the
// changelog, and new or changed tickets are filed.
func (s *Service) decideRevision(ctx context.Context, t store.Task, c ReadyCall, items []request.Item, tickets *ticketsDoc) error {
	next := store.StageImplementing
	if tickets != nil {
		next = store.StageFiling
	}
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		cur, err := tx.GetTask(ctx, t.ID)
		if err != nil {
			return err
		}
		if cur.Stage != t.Stage {
			return validate.Errorf("%s moved to stage %s meanwhile; try again", t.ID, cur.Stage)
		}
		if s.isFiling(t.ID) {
			return validate.Errorf("hopper is filing %s's tickets now; wait for the result", t.ID)
		}
		if err := stillAuto(ctx, tx, t.ID, c.approvedDocID); err != nil {
			return err
		}
		if err := cancelReadyCards(ctx, tx, t.ID); err != nil {
			return err
		}
		if err := cancelPlanFilingCards(ctx, tx, t.ID); err != nil {
			return err
		}
		if tickets != nil {
			if _, err := tx.CreateDoc(ctx, store.Doc{ID: tickets.id, TaskID: t.ID, Kind: store.DocMarkdown, Title: tickets.title, Path: tickets.path}); err != nil {
				return err
			}
		}
		var hide string
		p, err := tx.UpdatePlan(ctx, t.ID, "Auto mode: the planner decided the revision: "+c.Summary, func(p *store.Plan) error {
			p.FilingError, p.DocID = "", items[0].DocID
			p.RetroAsked = p.RetroAsked && next != store.StageFiling
			for i, sg := range p.Suggestions {
				if sg.Decided {
					continue
				}
				v, ok := c.verdictOf(sg.ID)
				if !ok {
					p.Suggestions[i].RequestID = ""
					continue
				}
				p.Suggestions[i].RequestID, p.Suggestions[i].Verdict, p.Suggestions[i].Reason = "", v.Verdict, v.Reason
				p.Suggestions[i].Decided, p.Suggestions[i].DecidedBy, p.Suggestions[i].DecidedAt = true, decidedByPlanner, s.now()
			}
			if tickets != nil {
				hide = p.TicketsDocID
				p.Tickets, p.TicketsDocID = tickets.yaml, tickets.id
			}
			return nil
		})
		if err != nil {
			return err
		}
		if hide != "" {
			if err := hideDoc(ctx, tx, hide); err != nil {
				return err
			}
		}
		if err := noteVerdicts(ctx, tx, t.ID, p, c.Answers, decidedByPlanner); err != nil {
			return err
		}
		if next == store.StageFiling {
			if err := toStage(ctx, tx, t.ID, next); err != nil {
				return err
			}
			if _, err := tx.DropPending(ctx, t.ID, store.SessionRoleMain, "the revision files more tickets", MessagePlanRetro); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		tickets.remove()
		return err
	}
	slog.Info("the planner decided a revision in auto mode", "task", t.ID, "suggestions", c.Answers, "files", tickets != nil)
	s.WakePlans()
	return nil
}

// stillAuto holds an auto revision to what decidesItself read: auto mode
// still on, the same approved plan doc, and no revision card raised for Ben
// since.
func stillAuto(ctx context.Context, tx store.Tx, taskID, approvedDocID string) error {
	p, err := tx.GetPlan(ctx, taskID)
	if err != nil {
		return err
	}
	if !p.Auto {
		return validate.Errorf("Ben turned auto mode off meanwhile; run hopper ready revision again to bring it to him on a card")
	}
	if p.DocID != approvedDocID {
		return validate.Errorf("the plan doc changed meanwhile; run hopper ready revision again")
	}
	cards, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestReview})
	if err != nil {
		return err
	}
	if id := openRevisionCard(cards); id != "" {
		return validate.Errorf("Ben's revision card %s is open; auto mode decides nothing until he answers it", id)
	}
	return nil
}

// noteVerdicts adds a changelog line for each suggestion of ids that was
// decided with a verdict: who decided it, what, and why.
func noteVerdicts(ctx context.Context, tx store.Tx, taskID string, p *store.Plan, ids []string, by string) error {
	who := "Ben"
	if by == decidedByPlanner {
		who = "The planner"
	}
	for _, sg := range p.Suggestions {
		if !slices.Contains(ids, sg.ID) || sg.Verdict == "" {
			continue
		}
		note := fmt.Sprintf("%s %s %s, %s from %s: %s. Why: %s", who, sg.Verdict, sg.ID, suggestionNoun(sg), sg.FromTicket, summaryLine(sg.What), sg.Reason)
		if _, err := tx.UpdatePlan(ctx, taskID, note, func(*store.Plan) error { return nil }); err != nil {
			return err
		}
	}
	return nil
}

// SetPlanAuto is Ben turning a plan's auto mode on or off. Its agent hears
// of it if the plan's tickets are being worked; otherwise the messages that
// wake it later say which mode it is in.
func (s *Service) SetPlanAuto(ctx context.Context, taskID string, on bool) (*store.Plan, error) {
	var updated *store.Plan
	err := s.store.InTx(ctx, func(tx store.Tx) error {
		t, err := tx.GetTask(ctx, taskID)
		if err != nil {
			return err
		}
		if t.Kind != store.TaskKindPlan || !t.ClosedAt.IsZero() || t.Stage == store.StageDone {
			return validate.Errorf("%s is not an open plan; only an open plan has auto mode", taskID)
		}
		p, err := tx.GetPlan(ctx, taskID)
		if err != nil {
			return err
		}
		if p.Auto == on {
			updated = p
			return nil
		}
		note := "Ben turned auto mode off: suggestions go to him on a card"
		if on {
			note = "Ben turned auto mode on: the planner decides suggestions itself"
		}
		if updated, err = tx.UpdatePlan(ctx, taskID, note, func(p *store.Plan) error {
			p.Auto = on
			return nil
		}); err != nil {
			return err
		}
		if t.Stage != store.StageImplementing && t.Stage != store.StageFiling {
			return nil
		}
		return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessagePlanAuto, Body: planAutoChanged(t.Ticket, on)})
	})
	if err != nil {
		return nil, err
	}
	slog.Info("Ben set a plan's auto mode", "task", taskID, "on", on)
	return updated, nil
}
