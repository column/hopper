package ids

import (
	"regexp"
	"slices"
	"testing"
	"time"
)

func TestNewIsAKindAnUnderscoreAndAKSUID(t *testing.T) {
	id := New(Todo)
	if !regexp.MustCompile(`^todo_[0-9A-Za-z]{27}$`).MatchString(id) {
		t.Fatalf("New(Todo) = %q", id)
	}
	if Kind(id) != Todo {
		t.Fatalf("Kind(%q) = %q, want todo", id, Kind(id))
	}
	if New(Todo) == id {
		t.Fatal("two IDs are the same")
	}
}

func TestIDsOfAKindSortByWhenTheyWereMade(t *testing.T) {
	start := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	var made []string
	for i := range 50 {
		made = append(made, NewAt(Task, start.Add(time.Duration(i)*time.Second)))
	}
	if !slices.IsSorted(made) {
		t.Fatalf("IDs made a second apart don't sort: %v", made)
	}
}

func TestTheKSUIDOfAKnownValue(t *testing.T) {
	var max [20]byte
	for i := range max {
		max[i] = 0xff
	}
	// The largest KSUID, from the KSUID spec.
	if got := encode(max); got != "aWgEPTl1tmebfsQzFP4bxwgy80V" {
		t.Fatalf("encode(max) = %q", got)
	}
	if got := encode([20]byte{}); got != "000000000000000000000000000" {
		t.Fatalf("encode(zero) = %q", got)
	}
}

func TestKindIsEmptyForAnOlderID(t *testing.T) {
	for _, id := range []string{"t-h10yve0m", "grant-abcdefgh", "", "task_short"} {
		if k := Kind(id); k != "" {
			t.Errorf("Kind(%q) = %q, want none", id, k)
		}
	}
}
