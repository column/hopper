// Package checks is what proves a ticket works once it is live: each check
// is something its coder runs at a time after the deploy (deploy+0, or
// deploy+2h, deploy+7d) and reports passed or failed with evidence.
package checks

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// State is where a check stands.
type State string

const (
	// Waiting is a check not yet due: its deploy has not happened, or its
	// offset after it has not passed.
	Waiting State = "waiting"
	// Running is a check that came due and was sent to the coder.
	Running State = "running"
	// Failed is a check the coder reported failed, whose card waits for Ben.
	Failed State = "failed"
	// Passed, Accepted (a failure Ben let stand), SentBack (a failure Ben
	// sent back to the coder, which made a new check) and Cancelled are
	// resolved.
	Passed    State = "passed"
	Accepted  State = "accepted"
	SentBack  State = "sent_back"
	Cancelled State = "cancelled"
)

// Unresolved reports whether a check in st still has something to happen:
// it waits, runs, or waits on Ben's answer to its failure.
func (st State) Unresolved() bool {
	return st == Waiting || st == Running || st == Failed
}

// Valid reports whether st is a state a check can be in.
func (st State) Valid() bool {
	switch st {
	case Waiting, Running, Failed, Passed, Accepted, SentBack, Cancelled:
		return true
	}
	return false
}

const (
	atPrefix = "deploy+"
	// MaxOffset is how long after the deploy a check may come due.
	MaxOffset = 90 * 24 * time.Hour
)

// ParseAt reads when a check comes due, as deploy+<duration>: deploy+0,
// deploy+30m, deploy+2h or deploy+7d. Empty is deploy+0.
func ParseAt(s string) (time.Duration, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, nil
	}
	rest, ok := strings.CutPrefix(s, atPrefix)
	if !ok {
		return 0, fmt.Errorf("%q: give the time after the deploy as deploy+<duration>, such as deploy+0, deploy+2h or deploy+7d", s)
	}
	d, err := parseDuration(rest)
	if err != nil {
		return 0, fmt.Errorf("%q: %w; use deploy+0, deploy+30m, deploy+2h or deploy+7d", s, err)
	}
	if d > MaxOffset {
		return 0, fmt.Errorf("%q is more than 90 days after the deploy", s)
	}
	if d%time.Minute != 0 {
		return 0, fmt.Errorf("%q is not a whole number of minutes; checks are timed to the minute", s)
	}
	return d, nil
}

var maxDays = int(MaxOffset / (24 * time.Hour))

// parseDuration reads a non-negative duration, with d for days.
func parseDuration(s string) (time.Duration, error) {
	if s == "0" {
		return 0, nil
	}
	if days, ok := strings.CutSuffix(s, "d"); ok && days != "" {
		n, err := strconv.Atoi(days)
		if err != nil || strconv.Itoa(n) != days || n < 0 {
			return 0, fmt.Errorf("%q is not a number of days", s)
		}
		if n > maxDays {
			return MaxOffset + 1, nil
		}
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q is not a duration", s)
	}
	if d < 0 {
		return 0, fmt.Errorf("%q is before the deploy", s)
	}
	return d, nil
}

// FormatAt is offset as ParseAt reads it: deploy+0, deploy+2h, deploy+7d.
func FormatAt(offset time.Duration) string {
	day := 24 * time.Hour
	switch {
	case offset <= 0:
		return atPrefix + "0"
	case offset%day == 0:
		return fmt.Sprintf("%s%dd", atPrefix, offset/day)
	case offset%time.Hour == 0:
		return fmt.Sprintf("%s%dh", atPrefix, offset/time.Hour)
	case offset%time.Minute == 0:
		return fmt.Sprintf("%s%dm", atPrefix, offset/time.Minute)
	}
	return atPrefix + offset.String()
}
