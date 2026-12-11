package brief

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/column/hopper/internal/validate"
)

// A brief is the goal, one to three sentences Ben reads coming to the task
// cold, and the task's todos, which are their own records (`hopper todo`).
// Status is optional: a note the todos don't carry. It is the summary of the
// review hopper raises from the brief, so it stops at that summary's limit
// and is never cut there.
const (
	GoalLimit   = 400
	StatusLimit = 400
	// MaxTodo, MaxDone and ItemLimit were the limits on the lists a brief
	// held before todos were records; a brief written then keeps them.
	MaxTodo   = 3
	MaxDone   = 3
	ItemLimit = 100
)

// Limits states every limit in one sentence, for the agent and the CLI.
func Limits() string {
	return fmt.Sprintf("goal %d characters, one to three sentences; status optional, %d", GoalLimit, StatusLimit)
}

// HowToWrite is how to write the brief, for the agent: Ben reads it knowing
// nothing of the ticket.
const HowToWrite = "Write the goal for Ben as if he has not read the ticket: one to three plain sentences on what this changes and why. " +
	"Where things stand is the todo list: `hopper todo add`, `start`, `done`, each a product-level step, not a fine-grained one. " +
	"Status is optional, for a note the todos don't carry."

type Fields struct {
	// Title names a chat; a task's comes from its ticket. Empty keeps it.
	Title  string   `json:"title,omitempty"`
	Goal   string   `json:"goal"`
	Status string   `json:"status"`
	Todo   []string `json:"todo"`
	Done   []string `json:"done"`
}

func (f Fields) Validate() error {
	if err := text("goal", f.Goal, GoalLimit, "one to three sentences a reader new to the ticket needs"); err != nil {
		return err
	}
	if n := utf8.RuneCountInString(f.Status); n > StatusLimit {
		return validate.Errorf("status is %d characters; the limit is %d. Cut %d: keep only what the todos don't say", n, StatusLimit, n-StatusLimit)
	}
	if len(f.Todo) > 0 || len(f.Done) > 0 {
		return validate.Errorf("--todo and --done are gone: todos are their own records now. " +
			"Use `hopper todo add \"<step>\"`, `hopper todo start <id>` and `hopper todo done <id>`; `hopper todo ls` lists them")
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
