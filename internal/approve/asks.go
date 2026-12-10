package approve

import (
	"context"
	"fmt"
	"strings"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/workflow"
)

// Asks are what Ben must do at the laptop before a bastion run's approved
// steps can start or finish: start the bastion, reconnect it, or answer its
// PIN prompt or touch.
func (s *Service) Asks(ctx context.Context, b site.BastionStatus) ([]workflow.Ask, error) {
	statuses, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	var asks []workflow.Ask
	for _, st := range statuses {
		if st.Site != run.SiteBastion {
			continue
		}
		queued, running := count(st, StepApproved), count(st, StepRunning)
		if key, reason := bastionAsk(b, queued, running); key != "" {
			asks = append(asks, workflow.Ask{TaskID: st.TaskID, Key: st.ID + ":" + key, Reason: reason})
		}
	}
	return asks, nil
}

func bastionAsk(b site.BastionStatus, queued, running int) (string, string) {
	waiting := queued
	if b.State == site.BastionLost || b.State == site.BastionStarting {
		waiting += running
	}
	if waiting == 0 {
		return "", ""
	}
	these := stepCount(waiting)
	switch {
	case b.State == site.BastionDown:
		return "start", fmt.Sprintf("Start a bastion: %s waiting on it", areWaiting(waiting))
	case b.State == site.BastionLost:
		return "reconnect", fmt.Sprintf("Reconnect the bastion: %s waiting on it", areWaiting(waiting))
	case b.State == site.BastionStarting && b.PINPrompt != "":
		return "pin", fmt.Sprintf("Enter your YubiKey PIN: the bastion for %s is waiting on it", these)
	case b.State == site.BastionStarting && TouchPrompt(b.Message):
		return "touch", fmt.Sprintf("Touch your YubiKey: the bastion for %s is waiting on it", these)
	}
	return "", ""
}

// TouchPrompt is whether attach's latest line asks Ben to touch the key.
func TouchPrompt(message string) bool {
	m := strings.ToLower(message)
	return strings.Contains(m, "touch") || strings.Contains(m, "user presence")
}

func count(st RunStatus, state StepState) int {
	n := 0
	for _, ss := range st.Steps {
		if ss.State == state {
			n++
		}
	}
	return n
}

func areWaiting(n int) string {
	if n == 1 {
		return "1 approved step is"
	}
	return fmt.Sprintf("%d approved steps are", n)
}

func stepCount(n int) string {
	if n == 1 {
		return "1 approved step"
	}
	return fmt.Sprintf("%d approved steps", n)
}
