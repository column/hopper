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
	Waiting  State = "waiting"
)

type Session struct {
	Running     bool
	LastEventAt time.Time
}

type Request struct {
	Title     string
	CreatedAt time.Time
}

type Input struct {
	Stage        string
	CreatedAt    time.Time
	Sessions     []Session
	OpenRequests []Request
	BriefNext    []string
}

// Verdict is who has the next move, why, and since when.
type Verdict struct {
	State  State
	Reason string
	Since  time.Time
}

// Reduce is the only place a task's state is computed; state is never stored.
// The rules are DESIGN.md's "Stage and state" table, in order. Snoozes (1),
// waits (4) and the concurrency cap (5) are not built yet.
func Reduce(in Input) Verdict {
	if len(in.OpenRequests) > 0 {
		oldest := slices.MinFunc(in.OpenRequests, func(a, b Request) int { return a.CreatedAt.Compare(b.CreatedAt) })
		return Verdict{NeedsYou, requestReason(oldest, len(in.OpenRequests)), oldest.CreatedAt}
	}
	running := slices.DeleteFunc(slices.Clone(in.Sessions), func(s Session) bool { return !s.Running })
	if len(running) > 0 {
		return Verdict{Working, workingReason(in.Stage, in.BriefNext), lastEvent(in.CreatedAt, running)}
	}
	if len(in.Sessions) == 0 {
		return Verdict{NeedsYou, "no session is running", in.CreatedAt}
	}
	return Verdict{NeedsYou, "idle, nothing asked", lastEvent(in.CreatedAt, in.Sessions)}
}

func requestReason(oldest Request, open int) string {
	if open == 1 {
		return oldest.Title
	}
	return fmt.Sprintf("%s (+%d more)", oldest.Title, open-1)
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

func workingReason(stage string, next []string) string {
	if len(next) == 0 {
		return stage
	}
	return stage + ": " + next[0]
}
