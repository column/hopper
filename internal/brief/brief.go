package brief

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/column/hopper/internal/validate"
)

// A brief is the goal, one to three sentences Ben reads coming to the task
// cold, and the task's todos, which are their own records (`hopper todo`).
// Status is optional: a note the todos don't carry. It is the summary of the
// review hopper raises from the brief, so it stops at that summary's limit
// and is never cut there.
//
// A ticket's brief also says what is live and the next step; a plan's says
// where it stands, the decisions so far and the next step.
const (
	GoalLimit     = 400
	StatusLimit   = 400
	LiveLimit     = 300
	NextLimit     = 300
	WhereLimit    = 400
	MaxDecisions  = 10
	DecisionLimit = 160
	// MaxTodo, MaxDone and ItemLimit were the limits on the lists a brief
	// held before todos were records; a brief written then keeps them.
	MaxTodo   = 3
	MaxDone   = 3
	ItemLimit = 100
)

// Kind is what the brief is of, which decides the fields it takes.
type Kind string

const (
	KindTicket Kind = "ticket"
	KindPlan   Kind = "plan"
	KindChat   Kind = "chat"
)

// Limits states every limit in one sentence, for the agent and the CLI.
func Limits() string {
	return fmt.Sprintf("goal %d characters, one to three sentences; status optional, %d; "+
		"a ticket's live %d and next %d; a plan's where %d, next %d, and up to %d decisions of %d each",
		GoalLimit, StatusLimit, LiveLimit, NextLimit, WhereLimit, NextLimit, MaxDecisions, DecisionLimit)
}

// HowToWrite is how to write the brief, for the agent: Ben reads it knowing
// nothing of the ticket.
const HowToWrite = "Write the goal for Ben as if he has not read the ticket: one to three plain sentences on what this changes and why. " +
	"Where things stand is the todo list: `hopper todo add`, `start`, `done`, each a product-level step, not a fine-grained one. " +
	"Status is optional, for a note the todos don't carry. " +
	"On a ticket, --next (required) is the next step, and --live is what is deployed, in Ben's words: it is kept until you set it again, and --live \"\" clears it. " +
	"On a plan, --where (required) is where the plan stands, --next (required) the next step, and each --decision \"D-<n>: <text>\" a decision so far: " +
	"the list is kept unless you give any --decision, which replaces it."

type Fields struct {
	// Title names a chat; a task's comes from its ticket. Empty keeps it.
	Title  string `json:"title,omitempty"`
	Goal   string `json:"goal"`
	Status string `json:"status"`
	// Live is nil to keep what is live, and empty to clear it.
	Live  *string `json:"live,omitempty"`
	Next  string  `json:"next,omitempty"`
	Where string  `json:"where,omitempty"`
	// Decisions, each "D-<n>: <text>", replace the plan's list when any is
	// given; none keeps it.
	Decisions []string `json:"decisions,omitempty"`
	Todo      []string `json:"todo"`
	Done      []string `json:"done"`
}

// Decision is one of a plan's decisions so far, which cards cite by ID.
type Decision struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

var decisionPattern = regexp.MustCompile(`^(D-[1-9][0-9]*): +(\S.*)$`)

// ParseDecision splits "D-3: Chain every ticket" into its ID and text.
func ParseDecision(s string) (Decision, error) {
	m := decisionPattern.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return Decision{}, validate.Errorf("decision %q must start with its ID, as in \"D-3: Chain every ticket\"", summary(s))
	}
	return Decision{ID: m[1], Text: m[2]}, nil
}

// ParseDecisions parses the decisions in the order given, refusing an ID
// given twice.
func ParseDecisions(raw []string) ([]Decision, error) {
	out := make([]Decision, 0, len(raw))
	seen := map[string]bool{}
	for _, s := range raw {
		d, err := ParseDecision(s)
		if err != nil {
			return nil, err
		}
		if seen[d.ID] {
			return nil, validate.Errorf("%s is given twice; give each decision once", d.ID)
		}
		seen[d.ID] = true
		out = append(out, d)
	}
	return out, nil
}

func summary(s string) string {
	if utf8.RuneCountInString(s) <= 40 {
		return s
	}
	return string([]rune(s)[:40]) + "…"
}

// Validate checks the fields for a brief of kind: their limits, the ones
// kind requires, and that it takes the ones given.
func (f Fields) Validate(kind Kind) error {
	if err := text("goal", f.Goal, GoalLimit, "one to three sentences a reader new to the ticket needs"); err != nil {
		return err
	}
	if err := optional("status", f.Status, StatusLimit, "keep only what the todos don't say"); err != nil {
		return err
	}
	if len(f.Todo) > 0 || len(f.Done) > 0 {
		return validate.Errorf("--todo and --done are gone: todos are their own records now. " +
			"Use `hopper todo add \"<step>\"`, `hopper todo start <id>` and `hopper todo done <id>`; `hopper todo ls` lists them")
	}
	if f.Live != nil {
		if err := optional("live", *f.Live, LiveLimit, "say what Ben can use now, not how it got there"); err != nil {
			return err
		}
	}
	if err := optional("next", f.Next, NextLimit, "name the one next step"); err != nil {
		return err
	}
	if err := optional("where", f.Where, WhereLimit, "say where the plan stands, not its history"); err != nil {
		return err
	}
	if err := decisions(f.Decisions); err != nil {
		return err
	}
	return f.fitKind(kind)
}

func (f Fields) fitKind(kind Kind) error {
	switch kind {
	case KindTicket:
		if f.Where != "" || len(f.Decisions) > 0 {
			return validate.Errorf("--where and --decision are a plan's; a ticket's brief takes --live and --next")
		}
		if strings.TrimSpace(f.Next) == "" {
			return validate.Errorf("--next is required on a ticket: the next step, as \"Run the deploy+0 check\" or \"Wait for Ben's review\". " +
				"--live says what is deployed")
		}
	case KindPlan:
		if f.Live != nil {
			return validate.Errorf("--live is a ticket's; a plan's brief takes --where, --next and --decision")
		}
		if strings.TrimSpace(f.Where) == "" {
			return validate.Errorf("--where is required on a plan: where it stands, as \"3 of 7 tickets done; briefs is in review\"")
		}
		if strings.TrimSpace(f.Next) == "" {
			return validate.Errorf("--next is required on a plan: its next step, as \"Decide sg-4 once home lands\"")
		}
	case KindChat:
		if f.Where != "" || len(f.Decisions) > 0 {
			return validate.Errorf("--where and --decision are a plan's; a chat's brief is --title, --goal and --status")
		}
	}
	return nil
}

func decisions(raw []string) error {
	if len(raw) > MaxDecisions {
		return validate.Errorf("%d decisions; the limit is %d. Keep the ones that still steer the plan", len(raw), MaxDecisions)
	}
	parsed, err := ParseDecisions(raw)
	if err != nil {
		return err
	}
	for i, d := range parsed {
		if n := utf8.RuneCountInString(strings.TrimSpace(raw[i])); n > DecisionLimit {
			return validate.Errorf("%s is %d characters; the limit is %d. Cut %d: the decision, not why", d.ID, n, DecisionLimit, n-DecisionLimit)
		}
	}
	return nil
}

func text(name, value string, limit int, hint string) error {
	if strings.TrimSpace(value) == "" {
		return validate.Errorf("%s is required", name)
	}
	return optional(name, value, limit, hint)
}

func optional(name, value string, limit int, hint string) error {
	if n := utf8.RuneCountInString(value); n > limit {
		return validate.Errorf("%s is %d characters; the limit is %d. Cut %d: %s", name, n, limit, n-limit, hint)
	}
	return nil
}
