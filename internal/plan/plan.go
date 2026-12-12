// Package plan reads and checks a plan's ticket file: the tickets a planning
// agent files under a parent, with the tickets each is blocked by.
package plan

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/column/hopper/internal/when"
)

// File is a plan's tickets. Name identifies the plan under its parent, so
// two plans under one parent keep their tickets apart. Repo is the repo of a
// ticket that names none.
type File struct {
	Name    string   `yaml:"name" json:"name"`
	Parent  string   `yaml:"parent" json:"parent,omitempty"`
	Repo    string   `yaml:"repo" json:"repo,omitempty"`
	Tickets []Ticket `yaml:"tickets" json:"tickets"`
}

// Ticket is one ticket of a plan. ID is its name within the file; BlockedBy
// names other tickets of the file by ID, or tickets already in Linear by
// identifier (ENG-123). Hold keeps it in Backlog after filing. StartAfter
// keeps it in Backlog until a time, such as "2026-12-20 09:00" or "3d" from
// its first filing, then hopper moves it to Todo. Look brings it to Ben on a
// running dev server before it ships.
type Ticket struct {
	ID                 string     `yaml:"id" json:"id"`
	Title              string     `yaml:"title" json:"title"`
	Repo               string     `yaml:"repo" json:"repo,omitempty"`
	BlockedBy          []string   `yaml:"blocked_by" json:"blocked_by,omitempty"`
	Description        string     `yaml:"description" json:"description"`
	Context            string     `yaml:"context" json:"context,omitempty"`
	AcceptanceCriteria []string   `yaml:"acceptance_criteria" json:"acceptance_criteria"`
	APIFields          *APIFields `yaml:"api_fields" json:"api_fields,omitempty"`
	Approach           string     `yaml:"approach" json:"approach,omitempty"`
	Files              []FileNote `yaml:"files" json:"files,omitempty"`
	Hold               bool       `yaml:"hold" json:"hold,omitempty"`
	StartAfter         string     `yaml:"start_after" json:"start_after,omitempty"`
	Look               bool       `yaml:"look" json:"look,omitempty"`
}

// FileNote is a file a ticket expects to change, and how.
type FileNote struct {
	Path   string `yaml:"path" json:"path"`
	Change string `yaml:"change" json:"change"`
}

// APIFields specifies an API response type a ticket adds or changes: every
// field it exposes, and the record's fields it deliberately does not.
type APIFields struct {
	DecisionRef string        `yaml:"decision_ref" json:"decision_ref,omitempty"`
	Fields      []APIField    `yaml:"fields" json:"fields"`
	NotExposed  []NotExposure `yaml:"not_exposed" json:"not_exposed,omitempty"`
}

type APIField struct {
	Name     string `yaml:"name" json:"name"`
	Type     string `yaml:"type" json:"type"`
	Required bool   `yaml:"required" json:"required"`
	Notes    string `yaml:"notes" json:"notes,omitempty"`
}

type NotExposure struct {
	Field  string `yaml:"field" json:"field"`
	Reason string `yaml:"reason" json:"reason"`
}

// ErrInvalid marks a ticket file that cannot be filed as it stands.
var ErrInvalid = errors.New("invalid plan")

var (
	identifierPattern = regexp.MustCompile(`^[A-Z][A-Z0-9]*-[0-9]+$`)
	// An ID is plain so it survives Linear's markdown in the marker line.
	idPattern     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*$`)
	markerPattern = regexp.MustCompile(`^` + markerPrefix + `([A-Za-z0-9][A-Za-z0-9-]*)/([A-Za-z0-9][A-Za-z0-9-]*)$`)
)

// markerPrefix starts the last line of every ticket's description, naming
// its plan and its ID in the plan: how a later filing of that plan finds the
// ticket, whatever its title or state, and tells it from an unrelated ticket
// or another plan's ticket with the same title or ID.
const markerPrefix = "hopper plan ticket: "

// Marker is the plan and ticket a filed ticket's description names in its
// last line. A matching line anywhere else, such as a quoted example, does
// not count.
func Marker(description string) (planName, id string, ok bool) {
	text := strings.TrimRight(description, " \t\r\n")
	last := text[strings.LastIndex(text, "\n")+1:]
	m := markerPattern.FindStringSubmatch(strings.TrimSpace(last))
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// MaxTickets bounds one filing, so it finishes inside its time budget.
const MaxTickets = 60

// IsIdentifier reports whether ref names a ticket in Linear rather than one
// of the file's.
func IsIdentifier(ref string) bool {
	return identifierPattern.MatchString(ref)
}

// Parse reads a ticket file in YAML. A field it does not know is an error, so
// a misspelt blocked_by is not silently dropped.
func Parse(data []byte) (File, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var f File
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("%w: read the ticket file: %w", ErrInvalid, err)
	}
	return f, nil
}

// Check reports everything wrong with the file at once: tickets without an
// ID, title or acceptance criteria, IDs or titles used twice (titles are how
// a second filing finds tickets the first one made), blockers it cannot
// resolve, and cycles. It returns the tickets in an order where every ticket
// comes after the tickets of the file that block it.
func (f File) Check() ([]Ticket, error) {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if !idPattern.MatchString(f.Name) {
		add("it needs a name, letters, digits and dashes, that stays the same each time it is filed (name: %q)", f.Name)
	}
	if len(f.Tickets) == 0 {
		add("it has no tickets")
	}
	if len(f.Tickets) > MaxTickets {
		add("it has %d tickets; file at most %d at a time", len(f.Tickets), MaxTickets)
	}
	byID := map[string]int{}
	titles := map[string]string{}
	for i, t := range f.Tickets {
		name := t.ID
		if strings.TrimSpace(t.ID) == "" {
			name = fmt.Sprintf("ticket %d", i+1)
			add("%s has no id", name)
		} else if _, dup := byID[t.ID]; dup {
			add("id %q is used twice", t.ID)
		} else if IsIdentifier(t.ID) {
			add("id %q looks like a Linear ticket; use a plain name such as %q", t.ID, fmt.Sprint(i+1))
		} else if !idPattern.MatchString(t.ID) {
			add("id %q may use only letters, digits and dashes", t.ID)
		}
		byID[t.ID] = i
		title := strings.TrimSpace(t.Title)
		switch {
		case title == "":
			add("%s has no title", name)
		case titles[strings.ToLower(title)] != "":
			add("%s and %s have the same title", titles[strings.ToLower(title)], name)
		default:
			titles[strings.ToLower(title)] = name
		}
		if len(nonEmpty(t.AcceptanceCriteria)) == 0 {
			add("%s has no acceptance criteria", name)
		}
		if t.APIFields != nil && len(t.APIFields.Fields) == 0 {
			add("%s has api_fields with no fields", name)
		}
		if t.StartAfter != "" {
			if _, err := when.Parse(t.StartAfter, time.Now()); err != nil {
				add("%s has start_after %v", name, err)
			}
			if t.Hold {
				add("%s has both hold and start_after; hold waits for Ben, start_after for a time, so give one", name)
			}
		}
	}
	for _, t := range f.Tickets {
		for _, b := range t.BlockedBy {
			_, ok := byID[b]
			switch {
			case b == t.ID:
				add("%s is blocked by itself", t.ID)
			case !ok && !IsIdentifier(b):
				add("%s is blocked by %q, which is neither a ticket in the file nor a Linear ticket", t.ID, b)
			}
		}
	}
	if len(problems) > 0 {
		return nil, fmt.Errorf("%w:\n- %s", ErrInvalid, strings.Join(problems, "\n- "))
	}
	order, cycle := f.order(byID)
	if cycle != nil {
		return nil, fmt.Errorf("%w: these tickets block each other in a cycle: %s", ErrInvalid, strings.Join(cycle, ", "))
	}
	return order, nil
}

// order sorts the tickets so blockers come first, keeping the file's order
// otherwise. When there is a cycle it returns the tickets left in it.
func (f File) order(byID map[string]int) ([]Ticket, []string) {
	placed := make([]bool, len(f.Tickets))
	var order []Ticket
	for len(order) < len(f.Tickets) {
		progress := false
		for i, t := range f.Tickets {
			if placed[i] || !blockersPlaced(t, byID, placed) {
				continue
			}
			placed[i], progress = true, true
			order = append(order, t)
		}
		if !progress {
			var cycle []string
			for i, t := range f.Tickets {
				if !placed[i] {
					cycle = append(cycle, t.ID)
				}
			}
			return nil, cycle
		}
	}
	return order, nil
}

func blockersPlaced(t Ticket, byID map[string]int, placed []bool) bool {
	for _, b := range t.BlockedBy {
		if i, ok := byID[b]; ok && !placed[i] {
			return false
		}
	}
	return true
}

// Body is a ticket's description in Linear: the description, then a section
// for each of context, acceptance criteria, API fields, approach and files
// that the plan filled in, then the marker line with the plan's name and the
// ticket's ID.
func (f File) Body(t Ticket) string {
	var b strings.Builder
	section := func(heading, text string) {
		if text = strings.TrimSpace(text); text != "" {
			if heading != "" {
				b.WriteString("## " + heading + "\n\n")
			}
			b.WriteString(text + "\n\n")
		}
	}
	section("", t.Description)
	section("Context", t.Context)
	section("Acceptance criteria", bullets(nonEmpty(t.AcceptanceCriteria)))
	section("API fields", t.APIFields.markdown())
	section("Approach", t.Approach)
	var files []string
	for _, f := range t.Files {
		files = append(files, "`"+f.Path+"`: "+f.Change)
	}
	section("Files", bullets(files))
	if t.StartAfter != "" {
		section("Start after", fmt.Sprintf(startAfterNote, strings.TrimSpace(t.StartAfter)))
	}
	if t.Look {
		section("Look", lookNote)
	}
	b.WriteString("---\n\n" + markerPrefix + f.Name + "/" + t.ID + "\n")
	return b.String()
}

// startAfterNote tells a start_after ticket's coder why it started when it
// did, and that its change is safe to ship once approved.
const startAfterNote = "Not before %s: hopper kept this ticket in Backlog until then. Once its PR is green and approved it is safe to merge and deploy."

// lookNote tells a look ticket's coder, from the start, what its review
// needs.
const lookNote = "Ben looks at this on a running dev server before it ships. Start the dev server on the box and `hopper link http://localhost:<port>` it: his look card waits for that link."

func (a *APIFields) markdown() string {
	if a == nil {
		return ""
	}
	var b strings.Builder
	if a.DecisionRef != "" {
		b.WriteString("Per " + a.DecisionRef + ".\n\n")
	}
	b.WriteString("| Field | Type | Required | Notes |\n|---|---|---|---|\n")
	for _, f := range a.Fields {
		required := "no"
		if f.Required {
			required = "yes"
		}
		fmt.Fprintf(&b, "| `%s` | `%s` | %s | %s |\n", f.Name, f.Type, required, f.Notes)
	}
	if len(a.NotExposed) > 0 {
		b.WriteString("\nNot exposed:\n")
		for _, n := range a.NotExposed {
			fmt.Fprintf(&b, "- `%s`: %s\n", n.Field, n.Reason)
		}
	}
	return b.String()
}

func bullets(items []string) string {
	var b strings.Builder
	for _, item := range items {
		b.WriteString("- " + item + "\n")
	}
	return b.String()
}

func nonEmpty(items []string) []string {
	var out []string
	for _, s := range items {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
