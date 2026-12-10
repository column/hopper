package linear

import "strings"

// repoLabelPrefix marks a label naming the repo a ticket's work is in, such
// as "repo:trellis".
const repoLabelPrefix = "repo:"

// RepoFromLabels is the repo a "repo:<name>" label names, or "" when there is
// none. The prefix is matched in any case and the name is lowercased.
func RepoFromLabels(labels []string) string {
	for _, label := range labels {
		if len(label) <= len(repoLabelPrefix) || !strings.EqualFold(label[:len(repoLabelPrefix)], repoLabelPrefix) {
			continue
		}
		if name := strings.ToLower(strings.TrimSpace(label[len(repoLabelPrefix):])); name != "" {
			return name
		}
	}
	return ""
}

// Human reports whether the ticket is labelled for a person, not an agent.
func (i Issue) Human() bool {
	for _, label := range i.Labels {
		if strings.EqualFold(label, "human") {
			return true
		}
	}
	return false
}

// Candidate reports whether ingest could make a task of the issue: it is in
// Todo, has no sub-issues (an issue with them organizes work rather than
// being some) and is not for a person.
func (i Issue) Candidate() bool {
	return strings.EqualFold(i.State, "todo") && !i.HasChildren && !i.Human()
}

// NotReady says why an issue whose task is queued should not start: it left
// Todo, gained sub-issues or is now for a person. key names the cause and is
// "" when the issue is ready. An issue in a started state is ready: hopper
// moves a ticket to In Progress as its task starts, and a start that fails is
// tried again.
func (i Issue) NotReady() (key, reason string) {
	switch {
	case i.StateType == "started":
		return "", ""
	case !strings.EqualFold(i.State, "todo"):
		return i.State, "Not in Todo (" + i.State + ")"
	case i.Human():
		return "human", "Labelled human in Linear"
	case i.HasChildren:
		return "sub-issues", "Has sub-issues in Linear"
	}
	return "", ""
}

// Work is what hopper has done on a blocker's ticket.
type Work int

const (
	// WorkNone is no open task for it.
	WorkNone Work = iota
	// WorkOpen is an open task whose PR has not merged.
	WorkOpen
	// WorkMerged is a task whose PR merged.
	WorkMerged
)

// Unresolved is the issue's blockers that still block it: hopper has work
// open on it, or Linear does not count it resolved and hopper has not merged
// its PR. A nil work is none for every ticket.
func (i Issue) Unresolved(work func(ticket string) Work) []Blocker {
	var out []Blocker
	for _, b := range i.Blockers {
		w := WorkNone
		if work != nil {
			w = work(b.Identifier)
		}
		if w == WorkOpen || (w == WorkNone && !ResolvedState(b.State)) {
			out = append(out, b)
		}
	}
	return out
}

// ResolvedState reports whether a workflow state is one a blocker no longer
// blocks from.
func ResolvedState(state string) bool {
	s := strings.ToLower(strings.TrimSpace(state))
	return s == "completed" || s == "done" || s == "validation" || strings.HasPrefix(s, "cancel")
}
