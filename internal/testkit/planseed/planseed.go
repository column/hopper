// Package planseed fills a scratch daemon's store with two plans whose
// tickets are at several steps, the way Linear and ingest would have left
// them, so the page has plans to show without Linear.
package planseed

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/column/hopper/internal/brief"
	"github.com/column/hopper/internal/checks"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

type ticket struct {
	id, title string
	// stage is its task's; empty files the ticket with no task yet.
	stage     store.Stage
	shipped   bool
	closed    bool
	blockedBy string
	// checkIn is when a later check comes due, after its deploy.
	checkIn time.Duration
	// failed is a check at the deploy its coder reported failed, on Ben's
	// card.
	failed string
	ask    string
	// askContext cites the plan's decisions, as the plan skill asks.
	askContext string
	// passed is the evidence of a check at the deploy that passed.
	passed string
	// goal, live and next are its brief; todos its steps, the first done;
	// app a dev server its coder linked.
	goal, live, next string
	todos            []string
	app              string
}

type plan struct {
	ticket, title, goal, where, next string
	auto                             bool
	decisions                        []brief.Decision
	// ask is the plan agent's own question for Ben.
	ask, askContext string
	tickets         []ticket
	// sub is a plan filed under this plan's ticket, with a card of its own.
	sub *ticket
}

var plans = []plan{
	{
		ticket: "ENG-901", title: "Plans first", auto: true,
		goal:  "Open the page on the plans in flight, with a page per plan and briefs with Live, Checks and Next.",
		where: "Briefs landed and validated; home is in coding, waiting on a question about the rail. The plan page waits on home.",
		next:  "Answer the rail question, then review home.",
		decisions: []brief.Decision{
			{ID: "D-1", Text: "Plans get their own route; tasks and chats keep theirs."},
			{ID: "D-2", Text: "Home is full width; the other pages keep a rail."},
			{ID: "D-3", Text: "No board library: five fixed columns."},
		},
		sub:        &ticket{id: "ENG-908", title: "Plans first: the chat page", ask: "Give the chat page its own rail?"},
		ask:        "File the chat page as a sixth ticket, or fold it into the plan page?",
		askContext: "D-1 gives plans their own route; a chat page is the same shape.",
		tickets: []ticket{
			{id: "ENG-902", title: "Design: the plans-first page", stage: store.StageLanded, shipped: true, closed: true},
			{id: "ENG-903", title: "Task brief fixed fields", stage: store.StageLanded, shipped: true, checkIn: 7 * 24 * time.Hour,
				failed: "brief show prints Live: it printed nothing for a ticket with no deploy",
				passed: "curl -s :7777/api/tasks/ENG-903 | jq .brief.live\n\"Briefs with Live and Next on main\"",
				goal:   "Give a ticket's brief fixed fields, Live and Next, so Ben sees what is deployed and what comes next.",
				live:   "Briefs with Live and Next on main.",
				next:   "Run the deploy+0 check on the plan brief.",
				todos:  []string{"Add Live and Next to the brief", "Show them on the page", "Check them live"},
				app:    "http://localhost:5173"},
			{id: "ENG-904", title: "Home shows the plans in flight", stage: store.StageCoding, ask: "Should the rail list chats under tasks, or apart?",
				askContext: "D-2 keeps a rail on every page but home."},
			{id: "ENG-905", title: "Plan page", stage: store.StageQueued, blockedBy: "ENG-904"},
			{id: "ENG-906", title: "Plan page, part two"},
			{id: "ENG-907", title: "Task page opens on its brief"},
		},
	},
	{
		ticket: "ENG-920", title: "WAF rules in batches",
		goal:  "Move the WAF rules to count mode in batches, watching each for false positives before blocking.",
		where: "Batch 1 is shipping; batch 2 is in coding.",
		next:  "Watch batch 1's deploy.",
		tickets: []ticket{
			{id: "ENG-921", title: "Batch 1: the SQLi rules", stage: store.StageLanded},
			{id: "ENG-922", title: "Batch 2: the XSS rules", stage: store.StageCoding},
			{id: "ENG-923", title: "Batch 3: the bot rules"},
		},
	},
}

// Seed adds the plans to st, their tasks in repo.
func Seed(ctx context.Context, st *store.Store, repo string) error {
	for _, p := range plans {
		if err := seedPlan(ctx, st, repo, p); err != nil {
			return fmt.Errorf("seed %s: %w", p.ticket, err)
		}
	}
	return nil
}

func seedPlan(ctx context.Context, st *store.Store, repo string, p plan) error {
	t, err := st.CreatePlanTask(ctx, store.Task{Ticket: p.ticket, Title: p.title, Repo: repo, Stage: store.StageImplementing}, p.goal)
	if err != nil {
		return err
	}
	parent, err := st.TrackParent(ctx, store.Parent{LinearID: "linear-" + p.ticket, Ticket: p.ticket, Title: p.title, Kind: store.ParentIssue, Repo: repo})
	if err != nil {
		return err
	}
	var filed []store.PlanTicket
	var heard []string
	for _, tk := range p.tickets {
		pt := store.PlanTicket{ID: tk.id, Identifier: tk.id, Title: tk.title, Repo: repo}
		if tk.blockedBy != "" {
			pt.BlockedBy = []string{tk.blockedBy}
		}
		filed = append(filed, pt)
		if tk.shipped {
			heard = append(heard, tk.id)
		}
		if tk.stage != "" {
			if err := seedTicket(ctx, st, repo, parent.ID, tk); err != nil {
				return fmt.Errorf("seed %s: %w", tk.id, err)
			}
		}
	}
	if _, err := st.UpdatePlan(ctx, t.ID, "Filed the tickets", func(pl *store.Plan) error {
		pl.Filed, pl.Heard, pl.Auto = filed, heard, p.auto
		return nil
	}); err != nil {
		return err
	}
	if _, err := st.UpdateBrief(ctx, t.ID, store.EventBriefUpdated, func(b *store.Brief) error {
		b.Goal, b.Where, b.Next, b.Decisions = p.goal, p.where, p.next, p.decisions
		return nil
	}); err != nil {
		return err
	}
	if p.sub != nil {
		sub, err := st.CreatePlanTask(ctx, store.Task{Ticket: p.sub.id, Title: p.sub.title, Repo: repo, ParentID: parent.ID, Stage: store.StageImplementing}, p.sub.title)
		if err != nil {
			return fmt.Errorf("seed %s: %w", p.sub.id, err)
		}
		if err := ask(ctx, st, sub.ID, request.Question{Text: p.sub.ask, Options: []string{"Yes", "No"}}); err != nil {
			return err
		}
	}
	if p.ask == "" {
		return nil
	}
	return ask(ctx, st, t.ID, request.Question{Text: p.ask, Options: []string{"A sixth ticket", "Fold it in"}, Context: p.askContext})
}

func ask(ctx context.Context, st *store.Store, taskID string, q request.Question) error {
	payload, err := json.Marshal(q)
	if err != nil {
		return err
	}
	_, err = st.CreateRequest(ctx, store.Request{TaskID: taskID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByAgent})
	return err
}

func seedTicket(ctx context.Context, st *store.Store, repo, parentID string, tk ticket) error {
	var waits []store.Wait
	if tk.blockedBy != "" {
		waits = append(waits, store.Wait{Kind: store.WaitBlockedBy, Key: tk.blockedBy, Reason: "Blocked by " + tk.blockedBy})
	}
	task := store.Task{Ticket: tk.id, Title: tk.title, ParentID: parentID, Repo: repo, Stage: tk.stage}
	if tk.stage == store.StageLanded {
		task.LandedSHA = "a1b2c3d4e5f6"
	}
	c, err := st.CreateTask(ctx, task, waits...)
	if err != nil {
		return err
	}
	if tk.shipped {
		if err := st.InTx(ctx, func(tx store.Tx) error {
			d, _, err := tx.RecordDeploy(ctx, store.Deploy{TaskID: c.ID, Kind: store.DeployLand, SHA: task.LandedSHA})
			if err != nil {
				return err
			}
			if tk.passed != "" {
				if err := passedCheck(ctx, tx, c.ID, d, tk.passed); err != nil {
					return err
				}
			}
			if tk.failed != "" {
				if err := failedCheck(ctx, tx, c.ID, d, tk.failed); err != nil {
					return err
				}
			}
			if tk.checkIn == 0 {
				return nil
			}
			_, err = tx.CreateCheck(ctx, store.Check{TaskID: c.ID, What: "The page shows Live and Next", Offset: tk.checkIn, DeployID: d.ID},
				store.Timer{DueAt: d.At.Add(tk.checkIn), Reason: "a later check"})
			return err
		}); err != nil {
			return err
		}
	}
	if err := seedBrief(ctx, st, c.ID, tk); err != nil {
		return err
	}
	if tk.closed {
		if _, err := st.UpdateTask(ctx, c.ID, func(t *store.Task) error {
			t.ClosedAt = time.Now()
			return nil
		}); err != nil {
			return err
		}
	}
	if tk.ask != "" {
		return ask(ctx, st, c.ID, request.Question{Text: tk.ask, Options: []string{"Under tasks", "Apart"}, Context: tk.askContext})
	}
	return nil
}

// seedBrief writes the ticket's brief, todos and app link, when it has them.
func seedBrief(ctx context.Context, st *store.Store, taskID string, tk ticket) error {
	if tk.goal == "" {
		return nil
	}
	if _, err := st.UpdateBrief(ctx, taskID, store.EventBriefUpdated, func(b *store.Brief) error {
		b.Goal, b.Live, b.Next = tk.goal, tk.live, tk.next
		return nil
	}); err != nil {
		return err
	}
	return st.InTx(ctx, func(tx store.Tx) error {
		for i, text := range tk.todos {
			state := store.TodoNotStarted
			if i == 0 {
				state = store.TodoDone
			}
			if _, err := tx.CreateTodo(ctx, store.Todo{TaskID: taskID, Text: text, State: state, By: store.TodoByAgent}); err != nil {
				return err
			}
		}
		if tk.app == "" {
			return nil
		}
		return tx.SetLink(ctx, taskID, store.LinkChange{URL: tk.app, Label: "dev server"})
	})
}

// passedCheck is a check at deploy d that the coder reported passed.
func passedCheck(ctx context.Context, tx store.Tx, taskID string, d *store.Deploy, evidence string) error {
	c, err := tx.CreateCheck(ctx, store.Check{TaskID: taskID, What: "The brief shows Live on the page", DeployID: d.ID}, store.Timer{DueAt: d.At, Reason: "a check"})
	if err != nil {
		return err
	}
	_, err = tx.UpdateCheck(ctx, c.ID, func(c *store.Check) error {
		c.State, c.Evidence = checks.Passed, evidence
		return nil
	})
	return err
}

// failedCheck is a check at deploy d that the coder reported failed, with
// the card hopper raises for it.
func failedCheck(ctx context.Context, tx store.Tx, taskID string, d *store.Deploy, evidence string) error {
	what := "hopper brief show prints Live"
	c, err := tx.CreateCheck(ctx, store.Check{TaskID: taskID, What: what, DeployID: d.ID}, store.Timer{DueAt: d.At, Reason: "a check"})
	if err != nil {
		return err
	}
	if _, err := tx.UpdateCheck(ctx, c.ID, func(c *store.Check) error {
		c.State, c.Evidence = checks.Failed, evidence
		return nil
	}); err != nil {
		return err
	}
	payload, err := json.Marshal(request.Question{
		Text:    "A check failed after the land: " + what,
		Options: []string{"Send back to the coder", "Accept"},
		Context: evidence,
		Action:  request.ActionCheckFailed,
		Key:     "check:" + c.ID,
	})
	if err != nil {
		return err
	}
	_, err = tx.CreateRequest(ctx, store.Request{TaskID: taskID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByDaemon})
	return err
}
