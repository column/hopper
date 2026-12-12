package brief

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

func ptr(s string) *string { return &s }

func TestFieldLimits(t *testing.T) {
	full := Fields{Goal: strings.Repeat("g", 400), Status: strings.Repeat("s", 400), Next: strings.Repeat("n", 300), Live: ptr(strings.Repeat("l", 300))}
	tests := []struct {
		name   string
		modify func(*Fields)
		want   string
	}{
		{"everything at its limit", func(*Fields) {}, ""},
		{"no status", func(f *Fields) { f.Status = "" }, ""},
		{"no live", func(f *Fields) { f.Live = nil }, ""},
		{"live cleared", func(f *Fields) { f.Live = ptr("") }, ""},
		{"a goal of a sentence or two", func(f *Fields) {
			f.Goal = "Todos become hopper's own records. The brief is the goal and the list."
		}, ""},
		{"limits count characters, not bytes", func(f *Fields) { f.Status = strings.Repeat("é", 400) }, ""},
		{"missing goal", func(f *Fields) { f.Goal = "" }, "goal is required"},
		{"long goal", func(f *Fields) { f.Goal += "g" }, "goal is 401 characters; the limit is 400. Cut 1: one to three sentences"},
		{"long status", func(f *Fields) { f.Status += strings.Repeat("s", 60) }, "status is 460 characters; the limit is 400. Cut 60: keep only what the todos don't say"},
		{"long live", func(f *Fields) { f.Live = ptr(*f.Live + "l") }, "live is 301 characters; the limit is 300"},
		{"long next", func(f *Fields) { f.Next += "n" }, "next is 301 characters; the limit is 300"},
		{"no next", func(f *Fields) { f.Next = " " }, "--next is required on a ticket"},
		{"a plan's where", func(f *Fields) { f.Where = "w" }, "--where and --decision are a plan's"},
		{"a plan's decision", func(f *Fields) { f.Decisions = []string{"D-1: x"} }, "--where and --decision are a plan's"},
		{"the old todo list", func(f *Fields) { f.Todo = []string{"a step"} }, "--todo and --done are gone"},
		{"the old done list", func(f *Fields) { f.Done = []string{"a step"} }, "hopper todo add"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := full
			tt.modify(&f)
			check(t, f.Validate(KindTicket), tt.want)
		})
	}
}

func TestPlanFields(t *testing.T) {
	decisions := make([]string, 10)
	for i := range decisions {
		decisions[i] = "D-" + string(rune('1'+i%9)) + strings.Repeat("0", i/9) + ": " + strings.Repeat("d", 155-i/9)
	}
	full := Fields{Goal: "g", Where: strings.Repeat("w", 400), Next: "n", Decisions: decisions}
	tests := []struct {
		name   string
		modify func(*Fields)
		want   string
	}{
		{"everything at its limit", func(*Fields) {}, ""},
		{"no decisions keeps the list", func(f *Fields) { f.Decisions = nil }, ""},
		{"no where", func(f *Fields) { f.Where = "" }, "--where is required on a plan"},
		{"no next", func(f *Fields) { f.Next = "" }, "--next is required on a plan"},
		{"long where", func(f *Fields) { f.Where += "w" }, "where is 401 characters; the limit is 400"},
		{"live", func(f *Fields) { f.Live = ptr("x") }, "--live is a ticket's"},
		{"eleven decisions", func(f *Fields) { f.Decisions = append(f.Decisions, "D-11: x") }, "11 decisions; the limit is 10"},
		{"a long decision", func(f *Fields) { f.Decisions = []string{"D-1: " + strings.Repeat("d", 156)} }, "D-1 is 161 characters; the limit is 160"},
		{"a decision without its ID", func(f *Fields) { f.Decisions = []string{"Chain every ticket"} }, `must start with its ID, as in "D-3: Chain every ticket"`},
		{"a decision given twice", func(f *Fields) { f.Decisions = []string{"D-2: a", "D-2: b"} }, "D-2 is given twice"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := full
			tt.modify(&f)
			check(t, f.Validate(KindPlan), tt.want)
		})
	}
}

func TestChatFields(t *testing.T) {
	check(t, Fields{Goal: "g"}.Validate(KindChat), "")
	check(t, Fields{Goal: "g", Next: "n"}.Validate(KindChat), "")
	check(t, Fields{Goal: "g", Where: "w"}.Validate(KindChat), "--where and --decision are a plan's")
}

func TestParseDecisions(t *testing.T) {
	got, err := ParseDecisions([]string{"D-3: Chain every ticket", "  D-10:   Plans first  "})
	if err != nil {
		t.Fatal(err)
	}
	want := []Decision{{"D-3", "Chain every ticket"}, {"D-10", "Plans first"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %+v, want %+v", got, want)
	}
	for _, bad := range []string{"D-0: x", "D-3:x", "D-3: ", "d-3: x", "D3: x"} {
		if _, err := ParseDecision(bad); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("ParseDecision(%q) = %v, want an invalid-input error", bad, err)
		}
	}
}

func check(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Errorf("got %v, want no error", err)
		}
		return
	}
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want an invalid-input error containing %q", err, want)
	}
}
