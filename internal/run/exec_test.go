package run

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/validate"
)

func clustersThenNodes() Request {
	return Request{
		Site:     SiteLaptop,
		Reason:   "r",
		Evidence: "e",
		Steps: []Step{
			{Tool: ToolAWS, Target: staging, Args: Args{"eks", "list-clusters"}, Capture: map[string]string{"cluster": ".clusters[0]"}},
			{Tool: ToolKubectl, Target: Target{Context: "eks-staging"}, Args: Args{"get", "nodes", "-l", "cluster={{cluster}}"}},
		},
	}
}

func TestComposeStepFillsCapturedValues(t *testing.T) {
	r := clustersThenNodes()
	cmd, err := r.ComposeStep(1, map[string]string{"cluster": "staging-a"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"kubectl", "--context", "eks-staging", "get", "nodes", "-l", "cluster=staging-a"}
	if !slices.Equal(cmd.Argv, want) {
		t.Errorf("argv = %q, want %q", cmd.Argv, want)
	}
}

func TestComposeStepRefusesAMissingOrSmuggledValue(t *testing.T) {
	r := clustersThenNodes()
	if _, err := r.ComposeStep(1, nil); err == nil || !strings.Contains(err.Error(), "not captured") {
		t.Errorf("missing capture: err = %v", err)
	}
	r.Steps[1].Args = Args{"get", "nodes", "{{cluster}}"}
	if _, err := r.ComposeStep(1, map[string]string{"cluster": "--context=eks-prod"}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("captured --context: err = %v, want invalid", err)
	}
}

func TestExecuteKeepsOutputAndTail(t *testing.T) {
	dir := t.TempDir()
	files := StepFiles{Stdout: filepath.Join(dir, "stdout"), Stderr: filepath.Join(dir, "stderr"), Output: filepath.Join(dir, "output")}
	var progress []string
	exec := func(_ context.Context, _ Command, out Output) (ExecResult, error) {
		if _, err := out.Stdout.Write([]byte("hello\n")); err != nil {
			return ExecResult{}, err
		}
		time.Sleep(30 * time.Millisecond)
		if _, err := out.Stderr.Write([]byte("warn\x1b[31m\n")); err != nil {
			return ExecResult{}, err
		}
		return ExecResult{ExitCode: 3}, nil
	}
	got := Execute(context.Background(), exec, Command{}, files, 10*time.Millisecond, func(tail string) {
		progress = append(progress, tail)
	})
	if got.Err != nil || got.Result.ExitCode != 3 || got.Tail != "hello\nwarn[31m" {
		t.Errorf("execution = %+v", got)
	}
	if len(progress) == 0 || progress[0] != "hello" {
		t.Errorf("progress = %q, want the first line reported while running", progress)
	}
	stdout, _ := os.ReadFile(files.Stdout)
	stderr, _ := os.ReadFile(files.Stderr)
	output, _ := os.ReadFile(files.Output)
	if string(stdout) != "hello\n" || string(stderr) != "warn\x1b[31m\n" || string(output) != "hello\nwarn\x1b[31m\n" {
		t.Errorf("files = %q, %q, %q; want the raw output, and both streams in order", stdout, stderr, output)
	}
	if again := Execute(context.Background(), exec, Command{}, files, time.Second, func(string) {}); again.Err == nil {
		t.Error("ran over an existing output file")
	}
}

func TestTailCutsAtALineStart(t *testing.T) {
	text := strings.Repeat("x", 10) + "\nline two\nline three\n"
	if got := Tail(text, 15); got != "line three" {
		t.Errorf("Tail = %q, want %q", got, "line three")
	}
	if got := Tail("a\r\nb\x07c\n\n", 100); got != "a\nbc" {
		t.Errorf("Tail = %q, want control characters removed", got)
	}
}
