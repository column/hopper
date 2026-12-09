package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
)

const (
	outputPoll = 150 * time.Millisecond
	// outputWindow is the most of a file the page is sent at one read; the
	// rest stays in the files.
	outputWindow = 1 << 20
	outputChunk  = 64 << 10
)

type outputEvent struct {
	Text string `json:"text"`
	// Skipped is how many bytes from the start were left out.
	Skipped int64 `json:"skipped,omitempty"`
}

type stepStateEvent struct {
	State     store.RunState `json:"state"`
	ExitCode  *int           `json:"exit_code,omitempty"`
	StartedAt time.Time      `json:"started_at,omitzero"`
	EndedAt   time.Time      `json:"ended_at,omitzero"`
}

func (s *Server) taskRuns(w http.ResponseWriter, r *http.Request) {
	s.serveRun(w, r, func(ctx context.Context) (any, error) { return s.runs.History(ctx, r.PathValue("id")) })
}

// runOutput streams a step's output as it is written, then its final state.
// The step's state is sent whenever it changes; after the final one the
// stream ends.
func (s *Server) runOutput(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	step, err := strconv.Atoi(r.PathValue("step"))
	if err != nil || step < 1 {
		writeError(w, http.StatusBadRequest, api.CodeInvalidParams, "step must be a number from 1")
		return
	}
	ctx := r.Context()
	out, err := s.runs.StepOutput(ctx, id, step)
	if err != nil {
		status, code := runErrorStatus(err)
		writeError(w, status, code, err.Error())
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)
	stream := &eventStream{w: w, rc: http.NewResponseController(w)}
	tail := &outputTail{}
	var sent *stepStateEvent
	ticks, stop := s.outputTicks()
	defer stop()
	for {
		final := out.Final()
		if err := tail.send(stream, out.Files, final); err != nil {
			slog.Debug("run output stream ended", "request", id, "step", step, "err", err)
			return
		}
		state := stepStateEvent{State: out.State, ExitCode: out.ExitCode, StartedAt: out.StartedAt, EndedAt: out.EndedAt}
		if sent == nil || !sameState(*sent, state) {
			if err := stream.send("state", state); err != nil {
				return
			}
			sent = &state
		}
		if final {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ticks:
		}
		if out, err = s.runs.StepOutput(ctx, id, step); err != nil {
			if ctx.Err() == nil {
				slog.Warn("read a step's output state", "request", id, "step", step, "err", err)
			}
			return
		}
	}
}

func pollEvery(d time.Duration) func() (<-chan time.Time, func()) {
	return func() (<-chan time.Time, func()) {
		t := time.NewTicker(d)
		return t.C, t.Stop
	}
}

func sameState(a, b stepStateEvent) bool {
	sameCode := (a.ExitCode == nil) == (b.ExitCode == nil) && (a.ExitCode == nil || *a.ExitCode == *b.ExitCode)
	return a.State == b.State && sameCode && a.StartedAt.Equal(b.StartedAt) && a.EndedAt.Equal(b.EndedAt)
}

type eventStream struct {
	w  io.Writer
	rc *http.ResponseController
}

func (e *eventStream) send(event string, data any) error {
	payload, err := json.Marshal(data)
	if err != nil {
		return fmt.Errorf("encode %s event: %w", event, err)
	}
	if _, err := fmt.Fprintf(e.w, "event: %s\ndata: %s\n\n", event, payload); err != nil {
		return fmt.Errorf("write %s event: %w", event, err)
	}
	return e.rc.Flush()
}

// outputTail reads a step's files from where it last stopped. Until the step
// ends it holds back a character cut short at the end of what was written.
type outputTail struct {
	file    int
	offset  int64
	pending []byte
}

func (t *outputTail) send(stream *eventStream, files []string, final bool) error {
	for t.file < len(files) {
		data, skipped, err := t.read(files[t.file])
		if err != nil {
			return err
		}
		text := t.take(data, final)
		for len(text) > 0 || skipped > 0 {
			n := min(len(text), outputChunk)
			for n > 0 && n < len(text) && !utf8.RuneStart(text[n]) {
				n--
			}
			if n == 0 {
				n = min(len(text), outputChunk)
			}
			if err := stream.send("output", outputEvent{Text: strings.ToValidUTF8(string(text[:n]), "\uFFFD"), Skipped: skipped}); err != nil {
				return err
			}
			text, skipped = text[n:], 0
		}
		// A file is done only once the step is: until then it may grow.
		if !final {
			return nil
		}
		t.file, t.offset, t.pending = t.file+1, 0, nil
	}
	return nil
}

// read returns what was written to path since the last read, at most its
// last outputWindow bytes: anything before that is skipped, whether it is
// the start of a long file or a burst written between two reads.
func (t *outputTail) read(path string) ([]byte, int64, error) {
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, 0, nil
	}
	if err != nil {
		return nil, 0, fmt.Errorf("open step output: %w", err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, fmt.Errorf("stat step output: %w", err)
	}
	var skipped int64
	if behind := info.Size() - t.offset; behind > outputWindow {
		skipped = behind - outputWindow
		t.offset += skipped
		t.pending = nil
	}
	if _, err := f.Seek(t.offset, io.SeekStart); err != nil {
		return nil, 0, fmt.Errorf("seek step output: %w", err)
	}
	data, err := io.ReadAll(io.LimitReader(f, outputWindow))
	if err != nil {
		return nil, 0, fmt.Errorf("read step output: %w", err)
	}
	t.offset += int64(len(data))
	if skipped > 0 {
		// Start after the skip at a character, not inside one.
		for len(data) > 0 && !utf8.RuneStart(data[0]) {
			data, skipped = data[1:], skipped+1
		}
	}
	return data, skipped, nil
}

func (t *outputTail) take(data []byte, final bool) []byte {
	text := append(t.pending, data...)
	t.pending = nil
	if final {
		return text
	}
	cut := completeUTF8(text)
	t.pending = append([]byte(nil), text[cut:]...)
	return text[:cut]
}

// completeUTF8 is the length of b without a character cut short at its end.
func completeUTF8(b []byte) int {
	for i := len(b) - 1; i >= 0 && i >= len(b)-utf8.UTFMax; i-- {
		if utf8.RuneStart(b[i]) {
			if utf8.FullRune(b[i:]) {
				return len(b)
			}
			return i
		}
	}
	return len(b)
}
