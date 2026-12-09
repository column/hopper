package run

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

func writeOutput(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stdout")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCaptureReadsValuesAtDotPaths(t *testing.T) {
	path := writeOutput(t, `{
		"clusters": ["staging", "prod"],
		"update": {"id": "abc-123", "count": 12345678901234567890, "done": true},
		"key-with_dash": {"x": 1.5}
	}`)
	got, err := CaptureFromFile(path, map[string]string{
		"first":  ".clusters[0]",
		"second": ".clusters[1]",
		"id":     ".update.id",
		"count":  ".update.count",
		"done":   ".update.done",
		"dashed": ".key-with_dash.x",
	})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"first":  "staging",
		"second": "prod",
		"id":     "abc-123",
		"count":  "12345678901234567890",
		"done":   "true",
		"dashed": "1.5",
	}
	for name, value := range want {
		if got[name] != value {
			t.Errorf("%s = %q, want %q", name, got[name], value)
		}
	}
}

func TestCaptureRefusesWhatIsNotOneValue(t *testing.T) {
	path := writeOutput(t, `{"list": [1], "obj": {"a": 1}, "nul": null, "evil": "a\u001b[2Jb", "s": "x"}`)
	tests := []struct {
		path string
		want string
	}{
		{".missing", "not in the output"},
		{".list[3]", "has 1 items"},
		{".s.deeper", "not in the output"},
		{".obj[0]", "not in the output"},
		{".list", "a list or an object"},
		{".obj", "a list or an object"},
		{".nul", "is null"},
		{".evil", "control character"},
	}
	for _, tt := range tests {
		_, err := CaptureFromFile(path, map[string]string{"v": tt.path})
		if err == nil || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want %q", tt.path, err, tt.want)
		}
	}
}

func TestCaptureNeedsJSON(t *testing.T) {
	for _, body := range []string{"", "NAME STATUS\nnode-1 Ready\n", `{"cut": `} {
		_, err := CaptureFromFile(writeOutput(t, body), map[string]string{"v": ".cut"})
		if err == nil {
			t.Errorf("%q: no error, want one", body)
		}
	}
}

func TestCapturePathsAreChecked(t *testing.T) {
	for _, path := range []string{"update.id", ".", ".a..b", ".a[", ".a[-1]", ".a[+1]", ".a[x]", ".a b", `.a"b`} {
		if _, err := parseCapturePath(path); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%q: err = %v, want invalid", path, err)
		}
	}
}
