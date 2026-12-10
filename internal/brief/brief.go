package brief

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/column/hopper/internal/validate"
)

// The limits keep a brief readable in a few seconds: one line of goal, two
// of status, and a handful of short items.
const (
	GoalLimit   = 120
	StatusLimit = 120
	MaxTodo     = 3
	MaxDone     = 3
	ItemLimit   = 100
)

// Limits states every limit in one sentence, for the agent and the CLI.
func Limits() string {
	return fmt.Sprintf("goal %d characters; status %d; up to %d --todo and %d --done, each %d",
		GoalLimit, StatusLimit, MaxTodo, MaxDone, ItemLimit)
}

type Fields struct {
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
	if err := text("goal", f.Goal, GoalLimit, "name the outcome, not the steps"); err != nil {
		return err
	}
	if err := text("status", f.Status, StatusLimit, "say where it stands now; what is finished goes in --done"); err != nil {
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
