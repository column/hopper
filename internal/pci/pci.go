// Package pci classes every command aimed at the cardholder data
// environment (D-8). A command on the allow table runs without a card, one
// on the never table cannot be raised or approved, and everything else is
// asked each time. The tables are code, not config: a row changes only
// through review.
package pci

import (
	"fmt"
	"slices"
	"strings"
)

type Class string

const (
	Allow Class = "allow"
	Ask   Class = "ask"
	Never Class = "never"
)

// Step is what Classify reads of a step: its tool, the namespace its
// target names (kubectl), and the agent's arguments, before hopper adds the
// profile, region, context or namespace.
type Step struct {
	Tool      string
	Namespace string
	Args      []string
}

// Verdict is a step's class, the table row that decided it, and why.
type Verdict struct {
	Class  Class
	Row    string
	Reason string
}

// Classify is pure: it reads only the step. Anything it cannot prove is on
// the allow table asks.
func Classify(s Step) Verdict {
	v := classify(s)
	if v.Class == Allow && slices.ContainsFunc(s.Args, func(a string) bool { return strings.Contains(a, "{{") }) {
		return Verdict{Ask, v.Row, "the step uses a value an earlier step captures, which the tables cannot class before it runs"}
	}
	return v
}

func classify(s Step) Verdict {
	switch s.Tool {
	case "aws":
		return classifyAWS(s.Args)
	case "kubectl":
		return classifyKubectl(s.Namespace, s.Args)
	case "terraform":
		return Verdict{Never, "B14", "terraform against PCI reads the state bucket"}
	}
	return Verdict{Never, "B13", "only aws and kubectl steps run on the pci site; application APIs are out of scope"}
}

// String is the verdict as a card or an error shows it.
func (v Verdict) String() string {
	if v.Row == "" {
		return fmt.Sprintf("%s: %s", v.Class, v.Reason)
	}
	return fmt.Sprintf("%s (%s): %s", v.Class, v.Row, v.Reason)
}

func ask(reason string) Verdict { return Verdict{Class: Ask, Reason: reason} }

// opMatches matches an operation against a pattern that is exact, or a
// prefix ending in *.
func opMatches(pattern, op string) bool {
	if prefix, wild := strings.CutSuffix(pattern, "*"); wild {
		return strings.HasPrefix(op, prefix)
	}
	return pattern == op
}
