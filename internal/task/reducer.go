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
	Running bool
}

type Request struct {
	Title     string
	CreatedAt time.Time
}

type Input struct {
	Stage        string
	Sessions     []Session
	OpenRequests []Request
	BriefNext    []string
}

// Reduce is the only place a task's state is computed; state is never stored.
// The rules are DESIGN.md's "Stage and state" table, in order. Snoozes (1),
// waits (4) and the concurrency cap (5) are not built yet.
func Reduce(in Input) (State, string) {
	if len(in.OpenRequests) > 0 {
		return NeedsYou, oldestRequest(in.OpenRequests)
	}
	if slices.ContainsFunc(in.Sessions, func(s Session) bool { return s.Running }) {
		return Working, workingReason(in.Stage, in.BriefNext)
	}
	if len(in.Sessions) == 0 {
		return NeedsYou, "no session is running"
	}
	return NeedsYou, "idle, nothing asked"
}

func oldestRequest(open []Request) string {
	oldest := slices.MinFunc(open, func(a, b Request) int { return a.CreatedAt.Compare(b.CreatedAt) })
	if len(open) == 1 {
		return oldest.Title
	}
	return fmt.Sprintf("%s (+%d more)", oldest.Title, len(open)-1)
}

func workingReason(stage string, next []string) string {
	if len(next) == 0 {
		return stage
	}
	return stage + ": " + next[0]
}
