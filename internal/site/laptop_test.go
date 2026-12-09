package site

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
)

func TestLaptopExecRunsTheArgumentListWithNoShell(t *testing.T) {
	var stdout bytes.Buffer
	got, err := NewLaptop().Exec(context.Background(), run.Command{Argv: []string{"/bin/echo", "$HOME; `id`"}}, run.Output{Stdout: &stdout, Stderr: &stdout})
	if err != nil || got.ExitCode != 0 {
		t.Fatalf("Exec = %+v, %v", got, err)
	}
	if stdout.String() != "$HOME; `id`\n" {
		t.Errorf("stdout = %q, want the argument as it was", stdout.String())
	}
}

func TestLaptopExecReportsTheExitCode(t *testing.T) {
	var out bytes.Buffer
	got, err := NewLaptop().Exec(context.Background(), run.Command{Argv: []string{"/usr/bin/false"}}, run.Output{Stdout: &out, Stderr: &out})
	if err != nil || got.ExitCode != 1 {
		t.Errorf("Exec = %+v, %v; want exit 1 and no error", got, err)
	}
	if _, err := NewLaptop().Exec(context.Background(), run.Command{Argv: []string{"/no/such/tool"}}, run.Output{Stdout: &out, Stderr: &out}); err == nil {
		t.Error("a missing tool ran")
	}
}

func TestLaptopExecStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	start := time.Now()
	_, err := NewLaptop().Exec(ctx, run.Command{Argv: []string{"/bin/sleep", "30"}}, run.Output{Stdout: &out, Stderr: &out})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Errorf("err = %v after %s; want it stopped by the deadline", err, time.Since(start))
	}
}
