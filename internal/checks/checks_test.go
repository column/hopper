package checks

import (
	"strings"
	"testing"
	"time"
)

func TestParseAt(t *testing.T) {
	for in, want := range map[string]time.Duration{
		"":           0,
		"deploy+0":   0,
		"deploy+30m": 30 * time.Minute,
		"deploy+2h":  2 * time.Hour,
		"deploy+7d":  7 * 24 * time.Hour,
		"deploy+90d": MaxOffset,
	} {
		got, err := ParseAt(in)
		if err != nil || got != want {
			t.Errorf("ParseAt(%q) = %v, %v; want %v", in, got, err, want)
		}
		if in != "" && FormatAt(got) != in {
			t.Errorf("FormatAt(%v) = %q; want %q", got, FormatAt(got), in)
		}
	}
}

func TestParseAtRefusesWithWhatToWrite(t *testing.T) {
	for in, says := range map[string]string{
		"2h":                           "deploy+<duration>",
		"merge+0":                      "deploy+<duration>",
		"deploy+":                      "deploy+0, deploy+30m",
		"deploy+-1h":                   "before the deploy",
		"deploy+xd":                    "not a number of days",
		"deploy+91d":                   "more than 90 days",
		"deploy+213504d":               "more than 90 days",
		"deploy+99999999999999999999d": "not a number of days",
		"deploy+500ms":                 "whole number of minutes",
		"deploy+90s":                   "whole number of minutes",
	} {
		_, err := ParseAt(in)
		if err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("ParseAt(%q) = %v; want an error saying %q", in, err, says)
		}
	}
}

func TestUnresolved(t *testing.T) {
	for _, st := range []State{Waiting, Running, Failed} {
		if !st.Unresolved() {
			t.Errorf("%s is resolved", st)
		}
	}
	for _, st := range []State{Passed, Accepted, SentBack, Cancelled} {
		if st.Unresolved() {
			t.Errorf("%s is unresolved", st)
		}
	}
}
