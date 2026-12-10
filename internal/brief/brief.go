package brief

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/column/hopper/internal/validate"
)

// The goal and status are written for Ben coming to the task cold: a few
// markdown bullets each, which the page renders. Goal holds about four
// bullets of a sentence each. Status is the summary of the review hopper
// raises from the brief, so it stops at that summary's limit and is never
// cut there. The lists stay a handful of short items.
const (
	GoalLimit   = 500
	StatusLimit = 400
	MaxTodo     = 3
	MaxDone     = 3
	ItemLimit   = 100
)

// Limits states every limit in one sentence, for the agent and the CLI.
func Limits() string {
	return fmt.Sprintf("goal %d characters and status %d, each a few markdown bullets on their own lines; up to %d --todo and %d --done, each %d",
		GoalLimit, StatusLimit, MaxTodo, MaxDone, ItemLimit)
}

// HowToWrite is how to write the goal and status, for the agent: Ben reads
// them knowing nothing of the ticket.
const HowToWrite = "Write the goal and status for Ben as if he has not read the ticket, simple and high level. " +
	"Goal: what the ticket changes and why, in a few - bullets, or one sentence only for a truly tiny ticket. " +
	"Status: where things stand and what is next, in - bullets."

type Fields struct {
	// Title names a chat; a task's comes from its ticket. Empty keeps it.
	Title  string   `json:"title,omitempty"`
	Goal   string   `json:"goal"`
	Status string   `json:"status"`
	Todo   []string `json:"todo"`
	Done   []string `json:"done"`
}

type list struct {
	item  string
	items []string
	max   int
	keep  string
}

func (f Fields) Validate() error {
	if err := text("goal", f.Goal, GoalLimit, "keep the few points a reader new to the ticket needs"); err != nil {
		return err
	}
	if err := text("status", f.Status, StatusLimit, "say where things stand and what is next; what is finished goes in --done"); err != nil {
		return err
	}
	lists := []list{
		{"todo item", f.Todo, MaxTodo, "keep the most immediate"},
		{"done item", f.Done, MaxDone, "keep what a fresh session must not redo"},
	}
	for _, l := range lists {
		if err := l.check(); err != nil {
			return err
		}
	}
	return nil
}

func text(name, value string, limit int, hint string) error {
	if strings.TrimSpace(value) == "" {
		return validate.Errorf("%s is required", name)
	}
	if n := utf8.RuneCountInString(value); n > limit {
		return validate.Errorf("%s is %d characters; the limit is %d. Cut %d: %s", name, n, limit, n-limit, hint)
	}
	return nil
}

func (l list) check() error {
	if n := len(l.items); n > l.max {
		return validate.Errorf("%d %ss; the limit is %d. Drop %d: %s", n, l.item, l.max, n-l.max, l.keep)
	}
	for i, v := range l.items {
		if err := text(fmt.Sprintf("%s %d", l.item, i+1), v, ItemLimit, "one plain clause"); err != nil {
			return err
		}
	}
	return nil
}
