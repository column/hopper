package workflow

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/column/hopper/internal/config"
	"github.com/column/hopper/internal/pr"
	"github.com/column/hopper/internal/request"
	"github.com/column/hopper/internal/store"
)

// githubProblem is a task's failing look at GitHub, since the first failure
// in a row.
type githubProblem struct {
	message string
	since   time.Time
}

const (
	keyGitHubFailed     = "github:failed"
	keyGitHubUnreadable = "github:unreadable:"
)

func (s *Service) githubProblem(taskID string) (githubProblem, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.github[taskID]
	return p, ok
}

// GitHubFailed records that a look at the task's PR failed: the task waits
// on GitHub, and Ben gets one error card saying what failed and what would
// fix it, until a look works.
func (s *Service) GitHubFailed(ctx context.Context, taskID string, failure error) error {
	t, err := s.store.GetTask(ctx, taskID)
	if err != nil {
		return err
	}
	if t.Stage != store.StagePR || !t.ClosedAt.IsZero() {
		return nil
	}
	message := githubMessage(failure)
	s.mu.Lock()
	p, ok := s.github[taskID]
	if !ok {
		p.since = s.now()
	}
	p.message = message
	s.github[taskID] = p
	s.mu.Unlock()

	number := 0
	if stored, err := s.store.GetPR(ctx, taskID); err == nil {
		number = stored.Number
	} else if !errors.Is(err, store.ErrNotFound) {
		return err
	}
	card := failedCard(number, message, s.config().GitHub.App)
	return s.store.InTx(ctx, func(tx store.Tx) error {
		return s.raiseGitHubCard(ctx, tx, taskID, card)
	})
}

// githubLooked settles the task's error cards after a look at its PR that
// worked: a failed look's card goes, and so does a card for a part GitHub
// now shows; a part it still refuses keeps, or gets, its card.
func (s *Service) githubLooked(ctx context.Context, tx store.Tx, taskID string, now pr.Status) error {
	s.mu.Lock()
	delete(s.github, taskID)
	s.mu.Unlock()
	wanted := map[string]request.Problem{}
	for _, u := range now.Unreadable {
		card := unreadableCard(now.Number, u, s.config().GitHub.App)
		wanted[card.Key] = card
	}
	cards, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestProblem, IncludeClosed: true})
	if err != nil {
		return err
	}
	for _, r := range cards {
		var e request.Problem
		if json.Unmarshal(r.Payload, &e) != nil || !strings.HasPrefix(e.Key, "github:") {
			continue
		}
		if _, still := wanted[e.Key]; still {
			continue
		}
		switch {
		case r.State == store.RequestOpen:
			if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestCancelled, func(r *store.Request) error {
				r.State = store.RequestCancelled
				return nil
			}); err != nil {
				return err
			}
			slog.Info("GitHub answers again; closed its error card", "task", taskID, "request", r.ID, "key", e.Key)
		case r.State == store.RequestAnswered && !e.Gone:
			e.Gone = true
			payload, err := json.Marshal(&e)
			if err != nil {
				return err
			}
			if _, err := tx.UpdateRequest(ctx, r.ID, store.EventRequestUpdated, func(r *store.Request) error {
				r.Payload = payload
				return nil
			}); err != nil {
				return err
			}
			slog.Info("GitHub answers again; a dismissed error card's problem is gone", "task", taskID, "request", r.ID, "key", e.Key)
		}
	}
	for _, card := range wanted {
		if err := s.raiseGitHubCard(ctx, tx, taskID, card); err != nil {
			return err
		}
	}
	return nil
}

// raiseGitHubCard raises card unless one with its key is open, or Ben
// dismissed one whose problem has not gone away since.
func (s *Service) raiseGitHubCard(ctx context.Context, tx store.Tx, taskID string, card request.Problem) error {
	cards, err := tx.ListRequests(ctx, store.RequestFilter{TaskID: taskID, Type: store.RequestProblem, IncludeClosed: true})
	if err != nil {
		return err
	}
	for _, r := range cards {
		var e request.Problem
		if json.Unmarshal(r.Payload, &e) != nil || e.Key != card.Key {
			continue
		}
		if r.State == store.RequestOpen || r.State == store.RequestAnswered && !e.Gone {
			return nil
		}
	}
	if err := raiseCard(taskID, store.RequestProblem, &card)(ctx, tx); err != nil {
		return err
	}
	slog.Warn("raised a GitHub error card", "task", taskID, "key", card.Key, "problem", card.Problem)
	return nil
}

// githubMessage is the failure as GitHub or gh put it, without the call.
func githubMessage(err error) string {
	return strings.TrimSpace(request.ProblemDetailWithin(err.Error()))
}

func prName(number int) string {
	if number == 0 {
		return "this task's PR"
	}
	return fmt.Sprintf("PR #%d", number)
}

// failedCard says why a look at the PR failed and what would fix it, for
// the gh login or, when one is configured, the GitHub App hopper reads with.
func failedCard(number int, message string, app config.GitHubApp) request.Problem {
	lower := strings.ToLower(message)
	card := request.Problem{Key: keyGitHubFailed, Detail: message}
	switch {
	case strings.Contains(lower, "resource not accessible") || strings.Contains(lower, "forbidden") || strings.Contains(lower, "http 403"):
		card.Problem = fmt.Sprintf("hopper can't read %s on GitHub: the token lacks a permission", prName(number))
		card.Fix = "Give the token gh uses on the daemon's machine read access to this repo's Pull requests, Contents, Commit statuses " +
			"and Actions (a fine-grained token), or the repo scope (a classic one). This card closes once a look at GitHub works."
		if app.ID != 0 {
			card.Fix = fmt.Sprintf("Give the GitHub App %d read access to Pull requests, Contents, Commit statuses, Checks and Actions, "+
				"and check that its installation on %s includes this repo (hopper doctor's github app line). "+
				"This card closes once a look at GitHub works.", app.ID, app.Org)
		}
	case strings.Contains(lower, "bad credentials") || strings.Contains(lower, "http 401") || strings.Contains(lower, "gh auth login"):
		card.Problem = "hopper can't reach GitHub: gh is not logged in"
		card.Fix = "Run gh auth login on the daemon's machine. This card closes once a look at GitHub works."
		if app.ID != 0 {
			card.Problem = "hopper can't reach GitHub: GitHub refused the App's credentials"
			card.Fix = fmt.Sprintf("Check that %s is GitHub App %d's current private key and that the App is still installed on %s "+
				"(hopper doctor's github app line). This card closes once a look at GitHub works.", app.Key, app.ID, app.Org)
		}
	default:
		card.Problem = fmt.Sprintf("hopper can't read %s on GitHub", prName(number))
		card.Fix = "hopper tries again at every poll; this card closes once a look at GitHub works."
	}
	return card
}

// unreadableCard asks for the permission that would show a part of the PR
// GitHub refuses.
func unreadableCard(number int, u pr.Unreadable, app config.GitHubApp) request.Problem {
	problem := fmt.Sprintf("hopper can't read the %s of %s on GitHub", u.Part, prName(number))
	fix := "Grant the token gh uses on the daemon's machine " + u.Grant + ". Until then hopper treats it as unknown, never as passing."
	switch u.Part {
	case pr.PartTeams:
		problem = fmt.Sprintf("hopper can't see which team is asked to review %s", prName(number))
		if app.ID != 0 {
			fix = fmt.Sprintf("Grant GitHub App %d Organization permissions: Members (read). Until then hopper treats it as unknown.", app.ID)
		}
	case pr.PartChecks:
		problem = fmt.Sprintf("hopper can't read the checks of %s on GitHub, so its CI is unknown", prName(number))
		fix = "Have the daemon read GitHub through a GitHub App with Checks (read): github.app_id and github.app_key in its config " +
			"(deploy/devbox/README.md). A fine-grained token cannot read check runs, and from Actions alone hopper sees only Actions jobs. " +
			"Until then CI is unknown, never running or passing."
		if app.ID != 0 {
			fix = fmt.Sprintf("Grant GitHub App %d Repository permissions: Checks (read) and Actions (read). "+
				"Until then CI is unknown, never running or passing.", app.ID)
		}
	}
	return request.Problem{
		Problem: problem,
		Detail:  request.ProblemDetailWithin(u.Err),
		Fix:     fix,
		Key:     keyGitHubUnreadable + u.Part,
	}
}
