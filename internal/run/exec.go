package run

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
	"unicode"
)

// ErrOutcomeUnknown means a command may have run, but how it ended was lost.
var ErrOutcomeUnknown = errors.New("whether it ran, and how it ended, is unknown")

// TailLimit is how much of the end of a step's output goes back to the agent.
const TailLimit = 2048

// Output receives a command's stdout and stderr as they arrive.
type Output struct {
	Stdout io.Writer
	Stderr io.Writer
}

type ExecResult struct {
	ExitCode  int
	StartedAt time.Time
	EndedAt   time.Time
}

// ExecFunc runs a composed command somewhere. An error means the command did
// not run to an exit code.
type ExecFunc func(ctx context.Context, cmd Command, out Output) (ExecResult, error)

// ComposeStep composes step i with the values earlier steps captured filled
// into its arguments, then checks the result as it checked the agent's own
// arguments, so a captured value cannot set the target.
func (r *Request) ComposeStep(i int, captured map[string]string) (Command, error) {
	s := r.Steps[i]
	args := make(Args, len(s.Args))
	for j, arg := range s.Args {
		var missing, nested string
		args[j] = captureRef.ReplaceAllStringFunc(arg, func(ref string) string {
			name := captureRef.FindStringSubmatch(ref)[1]
			value, ok := captured[name]
			if !ok {
				missing = name
			}
			if strings.Contains(value, "{{") {
				nested = value
			}
			return value
		})
		if missing != "" {
			return Command{}, stepError(i, argError(j, arg, "uses {{%s}}, which was not captured", missing))
		}
		if nested != "" {
			return Command{}, stepError(i, argError(j, arg, "would be filled with %q, which holds a {{ placeholder of its own", nested))
		}
	}
	s.Args = args
	cmd, err := s.compose(r.Site, r.fileMap())
	if err != nil {
		return Command{}, stepError(i, err)
	}
	return cmd, nil
}

// StepFiles are where a step's full output is kept. Output holds both
// streams in the order they arrived, as a terminal would show them.
type StepFiles struct {
	Stdout string
	Stderr string
	Output string
	// Plan is where a terraform plan step's plan file is kept.
	Plan string
}

// Execution is how one step ran: its result, the end of its output, and the
// error if it did not run to an exit code.
type Execution struct {
	Result ExecResult
	Tail   string
	Err    error
}

// Execute runs cmd through exec, writes stdout, stderr and both together to
// files, and calls progress with the end of the output every interval while
// it changes.
func Execute(
	ctx context.Context,
	exec ExecFunc,
	cmd Command,
	files StepFiles,
	interval time.Duration,
	progress func(tail string),
) Execution {
	stdout, err := createOutputFile(files.Stdout)
	if err != nil {
		return Execution{Err: err}
	}
	defer stdout.Close()
	stderr, err := createOutputFile(files.Stderr)
	if err != nil {
		return Execution{Err: err}
	}
	defer stderr.Close()
	combined, err := createOutputFile(files.Output)
	if err != nil {
		return Execution{Err: err}
	}
	defer combined.Close()
	output := &syncWriter{w: combined}

	tail := &tailBuffer{limit: 2 * TailLimit}
	done := make(chan struct{})
	var watching sync.WaitGroup
	watching.Go(func() { reportProgress(done, tail, interval, progress) })
	result, err := exec(ctx, cmd, Output{
		Stdout: io.MultiWriter(stdout, output, tail),
		Stderr: io.MultiWriter(stderr, output, tail),
	})
	close(done)
	watching.Wait()
	return Execution{Result: result, Tail: Tail(tail.String(), TailLimit), Err: err}
}

// SavePlan runs a terraform plan step, whose stdout is the saved plan file:
// that goes to plan, and what terraform prints, on stderr, is the step's
// output.
func SavePlan(exec ExecFunc, plan io.Writer) ExecFunc {
	return func(ctx context.Context, cmd Command, out Output) (ExecResult, error) {
		return exec(ctx, cmd, Output{Stdout: plan, Stderr: out.Stdout})
	}
}

// CreatePlanFile creates the file a plan step's plan file is written to.
func CreatePlanFile(path string) (*os.File, error) {
	return createOutputFile(path)
}

func createOutputFile(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("create output file: %w", err)
	}
	return f, nil
}

func reportProgress(
	done <-chan struct{},
	tail *tailBuffer,
	interval time.Duration,
	progress func(string),
) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	last := ""
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			if current := Tail(tail.String(), TailLimit); current != last {
				last = current
				progress(current)
			}
		}
	}
}

// syncWriter lets stdout and stderr, copied on their own goroutines, share
// one file.
type syncWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (s *syncWriter) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.w.Write(p)
}

// tailBuffer keeps the last bytes written to it, from both of a command's
// output streams.
type tailBuffer struct {
	mu    sync.Mutex
	buf   []byte
	limit int
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.limit; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}

// Tail keeps the end of text, from a line start where it can, within limit
// bytes, with control characters other than newline and tab removed so
// output cannot drive a terminal or the agent's input.
func Tail(text string, limit int) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return -1
		}
		return r
	}, text)
	text = strings.TrimRight(text, "\n")
	if len(text) <= limit {
		return strings.ToValidUTF8(text, "")
	}
	cut := text[len(text)-limit:]
	if nl := strings.IndexByte(cut, '\n'); nl >= 0 && nl < len(cut)-1 {
		cut = cut[nl+1:]
	}
	return strings.ToValidUTF8(cut, "")
}
