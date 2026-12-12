// Package planseed fills a scratch daemon's store with two plans whose
// tickets are at several steps, the way Linear and ingest would have left
// them, so the page has plans to show without Linear.
package planseed

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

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
	ask     string
}

type plan struct {
	ticket, title, goal, where, next string
	auto                             bool
	tickets                          []ticket
}

var plans = []plan{
	{
		ticket: "ENG-901", title: "Plans first", auto: true,
		goal:  "Open the page on the plans in flight, with a page per plan and briefs with Live, Checks and Next.",
		where: "Briefs landed and validated; home is in coding, waiting on a question about the rail. The plan page waits on home.",
		next:  "Answer the rail question, then review home.",
		tickets: []ticket{
			{id: "ENG-902", title: "Design: the plans-first page", stage: store.StageLanded, shipped: true, closed: true},
			{id: "ENG-903", title: "Task brief fixed fields", stage: store.StageLanded, shipped: true, checkIn: 7 * 24 * time.Hour},
			{id: "ENG-904", title: "Home shows the plans in flight", stage: store.StageCoding, ask: "Should the rail list chats under tasks, or apart?"},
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
	_, err = st.UpdateBrief(ctx, t.ID, store.EventBriefUpdated, func(b *store.Brief) error {
		b.Goal, b.Where, b.Next = p.goal, p.where, p.next
		return nil
	})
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
			if err != nil || tk.checkIn == 0 {
				return err
			}
			_, err = tx.CreateCheck(ctx, store.Check{TaskID: c.ID, What: "The page shows Live and Next", Offset: tk.checkIn, DeployID: d.ID},
				store.Timer{DueAt: d.At.Add(tk.checkIn), Reason: "a later check"})
			return err
		}); err != nil {
			return err
		}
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
		payload, err := json.Marshal(request.Question{Text: tk.ask, Options: []string{"Under tasks", "Apart"}})
		if err != nil {
			return err
		}
		if _, err := st.CreateRequest(ctx, store.Request{TaskID: c.ID, Type: store.RequestQuestion, Payload: payload, RaisedBy: store.RaisedByAgent}); err != nil {
			return err
		}
	}
	return nil
}
