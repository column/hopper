package plan

import (
	"errors"
	"strings"
	"testing"
)

func TestParseRejectsAFieldItDoesNotKnow(t *testing.T) {
	_, err := Parse([]byte("tickets:\n  - id: a\n    title: A\n    blocked_on: [b]\n"))
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "blocked_on") {
		t.Errorf("err = %v", err)
	}
}

func TestCheckOrdersBlockersFirstAndKeepsTheFileOrderOtherwise(t *testing.T) {
	f, err := Parse([]byte(`
name: widgets
parent: ENG-1
repo: hopper
tickets:
  - id: api
    title: The API
    blocked_by: [schema, ENG-9]
    acceptance_criteria: [it serves]
  - id: schema
    title: The schema
    acceptance_criteria: [it migrates]
  - id: docs
    title: The docs
    acceptance_criteria: [they read well]
`))
	if err != nil {
		t.Fatal(err)
	}
	order, err := f.Check()
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, tk := range order {
		ids = append(ids, tk.ID)
	}
	if got := strings.Join(ids, ","); got != "schema,docs,api" {
		t.Errorf("order = %s", got)
	}
}

func TestCheckReportsEveryProblemAtOnce(t *testing.T) {
	f := File{Tickets: []Ticket{
		{ID: "a", Title: "Same", AcceptanceCriteria: []string{"x"}, BlockedBy: []string{"a", "nope"}},
		{ID: "a", Title: "same", AcceptanceCriteria: []string{" "}},
		{Title: ""},
		{ID: "ENG-5", Title: "Looks like Linear", AcceptanceCriteria: []string{"x"}},
		{ID: "has_underscore", Title: "Plain", AcceptanceCriteria: []string{"x"}, APIFields: &APIFields{}},
	}}
	_, err := f.Check()
	if !errors.Is(err, ErrInvalid) {
		t.Fatalf("err = %v", err)
	}
	for _, want := range []string{
		`id "a" is used twice`, "have the same title", "has no acceptance criteria", "ticket 3 has no id",
		"ticket 3 has no title", "blocked by itself", `blocked by "nope"`, `id "ENG-5" looks like a Linear ticket`,
		"letters, digits and dashes", "api_fields with no fields",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q in:\n%v", want, err)
		}
	}
}

func TestCheckNamesTheTicketsInACycle(t *testing.T) {
	f := File{Name: "p", Tickets: []Ticket{
		{ID: "free", Title: "Free", AcceptanceCriteria: []string{"x"}},
		{ID: "a", Title: "A", AcceptanceCriteria: []string{"x"}, BlockedBy: []string{"b"}},
		{ID: "b", Title: "B", AcceptanceCriteria: []string{"x"}, BlockedBy: []string{"a"}},
	}}
	_, err := f.Check()
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "cycle: a, b") {
		t.Errorf("err = %v", err)
	}
}

func TestBodyHasEachSectionGivenAndEndsWithTheMarker(t *testing.T) {
	tk := Ticket{
		ID: "api", Description: "Do it.\n", AcceptanceCriteria: []string{"one", "", "two"}, Approach: "Like the others.",
		Files:     []FileNote{{Path: "a.go", Change: "new"}},
		APIFields: &APIFields{DecisionRef: "D-2", Fields: []APIField{{Name: "id", Type: "id.Widget", Required: true}}, NotExposed: []NotExposure{{Field: "secret", Reason: "internal"}}},
	}
	want := "Do it.\n\n## Acceptance criteria\n\n- one\n- two\n\n" +
		"## API fields\n\nPer D-2.\n\n| Field | Type | Required | Notes |\n|---|---|---|---|\n| `id` | `id.Widget` | yes |  |\n\nNot exposed:\n- `secret`: internal\n\n" +
		"## Approach\n\nLike the others.\n\n## Files\n\n- `a.go`: new\n\n---\n\nhopper plan ticket: widgets/api\n"
	body := File{Name: "widgets"}.Body(tk)
	if body != want {
		t.Errorf("body =\n%s\nwant\n%s", body, want)
	}
	if name, id, ok := Marker(body); !ok || name != "widgets" || id != "api" {
		t.Errorf("marker = %q %q %v", name, id, ok)
	}
}

func TestMarkerReadsOnlyTheLastLine(t *testing.T) {
	for desc, want := range map[string]string{
		"x\n\n---\n\nhopper plan ticket: widgets/a-1\n\n":                              "widgets/a-1",
		"An example:\n\nhopper plan ticket: widgets/schema\n\nand more text after it.": "",
		"hopper plan ticket: widgets/old\nhopper plan ticket: widgets/new":             "widgets/new",
		"x\nhopper plan ticket: schema":                                                "",
		"x\n> hopper plan ticket: widgets/schema":                                      "",
		"": "",
	} {
		got := ""
		if name, id, ok := Marker(desc); ok {
			got = name + "/" + id
		}
		if got != want {
			t.Errorf("Marker(%q) = %q, want %q", desc, got, want)
		}
	}
}

func TestCheckWantsAPlanName(t *testing.T) {
	f := File{Tickets: []Ticket{{ID: "a", Title: "A", AcceptanceCriteria: []string{"x"}}}}
	if _, err := f.Check(); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "needs a name") {
		t.Errorf("no name: %v", err)
	}
	f.Name = "widgets"
	if _, err := f.Check(); err != nil {
		t.Errorf("named: %v", err)
	}
}

func TestParseAcceptsHenrysTicketFields(t *testing.T) {
	f, err := Parse([]byte(`
name: widgets
tickets:
  - id: api
    title: Serve it
    context: Per D-1.
    approach: Like the others.
    files: [{path: a.go, change: new}]
    api_fields: {decision_ref: D-1, fields: [{name: id, type: id.X, required: true}]}
    acceptance_criteria: [it serves]
`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Check(); err != nil {
		t.Fatal(err)
	}
	if body := f.Body(f.Tickets[0]); !strings.Contains(body, "## Context\n\nPer D-1.") || !strings.Contains(body, "`a.go`: new") {
		t.Errorf("body = %s", body)
	}
}

func TestALookTicketParsesAndItsBodyTellsTheCoderBeforeTheMarker(t *testing.T) {
	f, err := Parse([]byte(`
name: widgets
tickets:
  - id: page
    title: The page
    look: true
    acceptance_criteria: [it shows]
  - id: api
    title: The API
    acceptance_criteria: [it serves]
`))
	if err != nil {
		t.Fatal(err)
	}
	if !f.Tickets[0].Look || f.Tickets[1].Look {
		t.Fatalf("tickets = %+v; want only the page marked look", f.Tickets)
	}
	body := f.Body(f.Tickets[0])
	if !strings.Contains(body, "## Look\n\nBen looks at this on a running dev server") {
		t.Errorf("body = %s", body)
	}
	if name, id, ok := Marker(body); !ok || name != "widgets" || id != "page" {
		t.Errorf("marker = %q %q %v; the look section goes before it", name, id, ok)
	}
	if strings.Contains(f.Body(f.Tickets[1]), "## Look") {
		t.Error("a plain ticket's body has the look section")
	}
}
