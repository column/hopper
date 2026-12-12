package task

import (
	"fmt"
	"slices"
	"time"
)

type State string

const (
	NeedsYou State = "needs you"
	Working  State = "working"
	// Waiting is a task held on something other than Ben or an agent: CI,
	// reviewers, a merge, a blocker, a run on the laptop, a time (hopper
	// wait), or its turn to start. The page keeps it out of the queue, in its
	// Waiting pane.
	Waiting State = "waiting"
)

type Session struct {
	Running     bool
	LastEventAt time.Time
}

type Request struct {
	Title     string
	CreatedAt time.Time
}

type Wait struct {
	Reason string
	Since  time.Time
}

type Input struct {
	// Kind is "task", "chat" or "plan"; Stage is empty for a chat.
	Kind  string
	Stage string
	// OverCap is set on a queued task when the tasks in coding or review,
	// with the queued ones ahead of it, fill the concurrency cap.
	OverCap bool
	// StartFailed is why the daemon stopped trying to start a queued task.
	StartFailed  string
	CreatedAt    time.Time
	Sessions     []Session
	OpenRequests []Request
	// Asks are what hopper up reports Ben must do at the laptop for a run:
	// the bastion's start, PIN or touch. One prompt at the top left of the
	// page serves every task, so a task waits on it rather than needing him.
	Asks      []Request
	BriefTodo []string
	// BriefDone counts the todos finished; with none open, the task is
	// finished.
	BriefDone int
	Waits     []Wait
	// AgentReview, set while the reviewer agent has the task, says whose
	// move it is.
	AgentReview string
	// Paused is why the task was paused, and PausedAt when; a paused task is
	// held until it is resumed.
	Paused   string
	PausedAt time.Time
}

// Verdict is who has the next move, why, and since when.
type Verdict struct {
	State  State
	Reason string
	Since  time.Time
}

const (
	kindChat      = "chat"
	kindPlan      = "plan"
	stageQueued   = "queued"
	stageChecking = "checking"

	ReasonInLine   = "In line to start"
	ReasonStarting = "Starting"
	// ReasonChecking is a closed ticket reopened to run a later check whose
	// checker has not started yet.
	ReasonChecking = "Starting the checker"
	// ReasonYourTurn is a chat whose agent ended its turn with every todo
	// finished and nothing asked: Ben replies, or closes it.
	ReasonYourTurn = "Your turn"
	// ReasonFinished is a task whose agent ended its turn with every todo
	// finished and nothing asked: Ben closes it, or types to its agent.
	ReasonFinished = "Finished"
)

// Reduce is the only place a task's state is computed; state is never stored.
// The rules are DESIGN.md's "State (the reducer)" table, in order. Ben's
// snooze (1) is not a rule of its own: a task held until a time is a date
// wait, which shows as waiting.
func Reduce(in Input) Verdict {
	if len(in.OpenRequests) > 0 {
		oldest := slices.MinFunc(in.OpenRequests, func(a, b Request) int { return a.CreatedAt.Compare(b.CreatedAt) })
		return Verdict{NeedsYou, countMore(oldest.Title, len(in.OpenRequests)), oldest.CreatedAt}
	}
	running := slices.DeleteFunc(slices.Clone(in.Sessions), func(s Session) bool { return !s.Running })
	if len(running) > 0 {
		return Verdict{Working, workingReason(in.Stage, in.BriefTodo), lastEvent(in.CreatedAt, running)}
	}
	if len(in.Asks) > 0 {
		oldest := slices.MinFunc(in.Asks, func(a, b Request) int { return a.CreatedAt.Compare(b.CreatedAt) })
		return Verdict{Waiting, countMore(oldest.Title, len(in.Asks)), oldest.CreatedAt}
	}
	if in.Paused != "" {
		return Verdict{Waiting, "Paused: " + in.Paused, in.PausedAt}
	}
	if len(in.Waits) > 0 {
		oldest := slices.MinFunc(in.Waits, func(a, b Wait) int { return a.Since.Compare(b.Since) })
		return Verdict{Waiting, countMore(oldest.Reason, len(in.Waits)), oldest.Since}
	}
	if in.AgentReview != "" {
		return Verdict{Working, in.AgentReview, lastEvent(in.CreatedAt, in.Sessions)}
	}
	if in.Stage == stageQueued && in.Kind != kindChat {
		if in.StartFailed != "" {
			return Verdict{NeedsYou, "Not started: " + in.StartFailed, in.CreatedAt}
		}
		if in.OverCap {
			return Verdict{Waiting, ReasonInLine, in.CreatedAt}
		}
		return Verdict{Working, ReasonStarting, in.CreatedAt}
	}
	if in.Stage == stageChecking && len(in.Sessions) == 0 {
		if in.StartFailed != "" {
			return Verdict{NeedsYou, "Checker not started: " + in.StartFailed, in.CreatedAt}
		}
		return Verdict{Working, ReasonChecking, in.CreatedAt}
	}
	if in.Kind == kindChat {
		return Verdict{NeedsYou, chatIdle(len(in.BriefTodo)), lastEvent(in.CreatedAt, in.Sessions)}
	}
	if in.Kind == kindPlan {
		return planIdle(in)
	}
	if len(in.Sessions) == 0 {
		return Verdict{NeedsYou, "no session is running", in.CreatedAt}
	}
	if len(in.BriefTodo) == 0 && in.BriefDone > 0 {
		return Verdict{NeedsYou, ReasonFinished, lastEvent(in.CreatedAt, in.Sessions)}
	}
	return Verdict{NeedsYou, "idle, nothing asked", lastEvent(in.CreatedAt, in.Sessions)}
}

// Reasons for a plan with nothing asked and its agent idle.
const (
	ReasonFiling       = "Filing the tickets"
	ReasonImplementing = "Implementing: its tickets are being worked"
	ReasonPlanDone     = "Done: every ticket landed or was dropped"
)

// planIdle is where a plan stands while its agent is idle: starting, filing
// and implementing are hopper's and the tickets' moves; a done plan is Ben's
// to close, and one idle while it is shaped needs him.
func planIdle(in Input) Verdict {
	switch {
	case in.StartFailed != "":
		return Verdict{NeedsYou, "Not started: " + in.StartFailed, in.CreatedAt}
	case len(in.Sessions) == 0:
		return Verdict{Working, ReasonStarting, in.CreatedAt}
	}
	since := lastEvent(in.CreatedAt, in.Sessions)
	switch in.Stage {
	case "filing":
		return Verdict{Working, ReasonFiling, since}
	case "implementing":
		return Verdict{Waiting, ReasonImplementing, since}
	case "done":
		return Verdict{NeedsYou, ReasonPlanDone, since}
	}
	return Verdict{NeedsYou, "idle, nothing asked", since}
}

func countMore(first string, n int) string {
	if n == 1 {
		return first
	}
	return fmt.Sprintf("%s (+%d more)", first, n-1)
}

// Sessions record only the hooks that change their state (start, turn start,
// turn end), so the last one marks when the current state began.
func lastEvent(created time.Time, sessions []Session) time.Time {
	latest := created
	for _, s := range sessions {
		if s.LastEventAt.After(latest) {
			latest = s.LastEventAt
		}
	}
	return latest
}

func workingReason(stage string, todo []string) string {
	switch {
	case len(todo) == 0:
		return stage
	case stage == "":
		return todo[0]
	}
	return stage + ": " + todo[0]
}

// chatIdle is why an idle chat needs Ben: it stopped with todos open, or it
// is his turn.
func chatIdle(open int) string {
	switch open {
	case 0:
		return ReasonYourTurn
	case 1:
		return "Stopped with 1 todo open"
	}
	return fmt.Sprintf("Stopped with %d todos open", open)
}
