package web

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/store"
)

type sseEvent struct {
	name string
	data string
}

// openOutput opens a step's output stream and returns its events as they
// arrive; the channel closes when the stream ends.
func (h *harness) openOutput(path string) (*http.Response, <-chan sseEvent) {
	h.t.Helper()
	req, err := http.NewRequest("GET", h.url+path, nil)
	if err != nil {
		h.t.Fatal(err)
	}
	req.AddCookie(h.cookie)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { resp.Body.Close() })
	events := make(chan sseEvent, 64)
	go func() {
		defer close(events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 1<<20)
		var e sseEvent
		for sc.Scan() {
			line := sc.Text()
			switch {
			case strings.HasPrefix(line, "event: "):
				e.name = strings.TrimPrefix(line, "event: ")
			case strings.HasPrefix(line, "data: "):
				e.data = strings.TrimPrefix(line, "data: ")
			case line == "":
				events <- e
				e = sseEvent{}
			}
		}
	}()
	return resp, events
}

func next(t *testing.T, events <-chan sseEvent) sseEvent {
	t.Helper()
	select {
	case e, ok := <-events:
		if !ok {
			t.Fatal("the stream ended")
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return sseEvent{}
}

func outputText(t *testing.T, e sseEvent) string {
	t.Helper()
	if e.name != "output" {
		t.Fatalf("event %s %s, want output", e.name, e.data)
	}
	var o outputEvent
	if err := json.Unmarshal([]byte(e.data), &o); err != nil {
		t.Fatal(err)
	}
	return o.Text
}

// pollByHand makes the stream read the files again only when the test sends
// on the returned channel; the send returns once the stream has taken it.
func pollByHand(h *harness) chan<- time.Time {
	h.t.Helper()
	ticks := make(chan time.Time)
	h.srv.outputTicks = func() (<-chan time.Time, func()) { return ticks, func() {} }
	return ticks
}

func TestRunOutputStreamsWhileTheStepRuns(t *testing.T) {
	h := newHarness(t)
	poll := pollByHand(h)
	path := filepath.Join(t.TempDir(), "step-1.output")
	h.runs.setOutput(approve.StepOutput{State: store.RunApproved})

	resp, events := h.openOutput("/api/runs/r-1/steps/1/output")
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("status %d, type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
	if e := next(t, events); e.name != "state" || !strings.Contains(e.data, `"state":"approved"`) {
		t.Fatalf("first event %+v, want the approved state", e)
	}

	// The step has written "hello é" up to the middle of the é.
	if err := os.WriteFile(path, []byte("hello \xc3"), 0o600); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	h.runs.setOutput(approve.StepOutput{Files: []string{path}, State: store.RunRunning, StartedAt: started})
	poll <- time.Time{}
	if got := outputText(t, next(t, events)); got != "hello " {
		t.Errorf("output %q, want what was written so far without the cut character", got)
	}
	if e := next(t, events); e.name != "state" || !strings.Contains(e.data, `"state":"running"`) {
		t.Errorf("event %+v, want running", e)
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte("\xa9\nbye\n")); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	code := 0
	h.runs.setOutput(approve.StepOutput{Files: []string{path}, State: store.RunSucceeded, ExitCode: &code, StartedAt: started, EndedAt: started.Add(time.Second)})
	poll <- time.Time{}
	if got := outputText(t, next(t, events)); got != "é\nbye\n" {
		t.Errorf("output %q, want the rest", got)
	}
	if e := next(t, events); e.name != "state" || !strings.Contains(e.data, `"state":"succeeded","exit_code":0`) {
		t.Errorf("event %+v, want succeeded with exit 0", e)
	}
	select {
	case e, ok := <-events:
		if ok {
			t.Errorf("event %+v after the final state, want the stream to end", e)
		}
	case <-time.After(5 * time.Second):
		t.Error("the stream did not end after the final state")
	}
}

// collect reads a stream to its end and returns the text and skipped bytes.
func collect(t *testing.T, events <-chan sseEvent) (string, int64) {
	t.Helper()
	var text strings.Builder
	var skipped int64
	for e := range events {
		if e.name == "state" {
			continue
		}
		var o outputEvent
		if err := json.Unmarshal([]byte(e.data), &o); err != nil {
			t.Fatal(err)
		}
		text.WriteString(o.Text)
		skipped += o.Skipped
	}
	return text.String(), skipped
}

func TestRunOutputSendsTheEndOfEachLongFile(t *testing.T) {
	h := newHarness(t)
	dir := t.TempDir()
	stdout, stderr := filepath.Join(dir, "step-1.stdout"), filepath.Join(dir, "step-1.stderr")
	longOut := strings.Repeat("x", outputWindow+10) + "end of stdout\n"
	longErr := strings.Repeat("y", outputWindow+20) + "end of stderr\n"
	if err := os.WriteFile(stdout, []byte(longOut), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(stderr, []byte(longErr), 0o600); err != nil {
		t.Fatal(err)
	}
	h.runs.setOutput(approve.StepOutput{Files: []string{stdout, stderr}, State: store.RunFailed})

	_, events := h.openOutput("/api/runs/r-1/steps/1/output")
	got, skipped := collect(t, events)
	if want := int64(len(longOut) + len(longErr) - 2*outputWindow); skipped != want {
		t.Errorf("skipped %d, want %d", skipped, want)
	}
	if len(got) != 2*outputWindow || !strings.Contains(got, "end of stdout\nyyy") || !strings.HasSuffix(got, "end of stderr\n") {
		t.Errorf("sent %d bytes ending %q; want the last window of each file", len(got), got[max(0, len(got)-30):])
	}

	resp, body := h.do(call{method: "GET", path: "/api/runs/r-1/steps/2/output", cookie: h.cookie})
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("undecided step: %d %s, want 404", resp.StatusCode, body)
	}
}

func TestRunOutputCutsABurstWrittenBetweenReads(t *testing.T) {
	h := newHarness(t)
	poll := pollByHand(h)
	path := filepath.Join(t.TempDir(), "step-1.output")
	if err := os.WriteFile(path, []byte("first\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.runs.setOutput(approve.StepOutput{Files: []string{path}, State: store.RunRunning})
	_, events := h.openOutput("/api/runs/r-1/steps/1/output")
	if got := outputText(t, next(t, events)); got != "first\n" {
		t.Fatalf("output %q", got)
	}

	burst := strings.Repeat("z", 3*outputWindow) + "last\n"
	f, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write([]byte(burst)); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	h.runs.setOutput(approve.StepOutput{Files: []string{path}, State: store.RunSucceeded})
	poll <- time.Time{}
	got, skipped := collect(t, events)
	if skipped != int64(len(burst)-outputWindow) || len(got) != outputWindow || !strings.HasSuffix(got, "last\n") {
		t.Errorf("sent %d bytes, skipped %d; want only the burst's last %d bytes", len(got), skipped, outputWindow)
	}
}
