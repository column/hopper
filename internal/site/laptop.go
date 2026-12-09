package site

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"syscall"
	"time"

	"github.com/column/hopper/internal/run"
)

// killWait bounds how long a killed command's output pipes may stay open.
const killWait = 5 * time.Second

// Laptop runs commands on this machine with its own AWS config and
// kubeconfig, as the aws CLI and kubectl would.
type Laptop struct {
	loadResolver func() (run.Resolver, error)
	now          func() time.Time
}

func NewLaptop() *Laptop {
	return &Laptop{loadResolver: run.LoadLocalResolver, now: time.Now}
}

func (l *Laptop) Name() run.Site { return run.SiteLaptop }

// Resolve reads the configs again each time, so what Ben approves matches
// the files as they are now.
func (l *Laptop) Resolve(
	_ context.Context,
	step run.Step,
	cmd run.Command,
) (run.Resolved, error) {
	resolver, err := l.loadResolver()
	if err != nil {
		return run.Resolved{}, err
	}
	return resolver.Resolve(step, cmd)
}

func (l *Laptop) Ready(context.Context) (Status, error) {
	return Status{Ready: true}, nil
}

func (l *Laptop) Await(context.Context) error { return nil }

func (l *Laptop) Warning([]run.Command) string { return "" }

// Exec runs the argument list directly, with no shell, in its own process
// group so a Ctrl-C meant for hopper up does not reach it. Cancelling ctx
// kills the group.
func (l *Laptop) Exec(
	ctx context.Context,
	cmd run.Command,
	out run.Output,
) (run.ExecResult, error) {
	if len(cmd.Argv) == 0 {
		return run.ExecResult{}, errors.New("exec: empty argument list")
	}
	c := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	c.Stdout, c.Stderr = out.Stdout, out.Stderr
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	c.Cancel = func() error { return syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }
	c.WaitDelay = killWait

	result := run.ExecResult{StartedAt: l.now()}
	err := c.Run()
	result.EndedAt = l.now()
	if err == nil {
		return result, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return result, fmt.Errorf("%s stopped: %w", cmd.Argv[0], ctxErr)
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) && exitErr.ExitCode() >= 0 {
		result.ExitCode = exitErr.ExitCode()
		return result, nil
	}
	return result, fmt.Errorf("run %s: %w", cmd.Argv[0], err)
}
