package site

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"

	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/validate"
)

const (
	// killWait bounds how long a killed command's output pipes may stay open.
	killWait = 5 * time.Second
	// pciAccount is the AWS account of the cardholder data environment.
	pciAccount = "767828725818"
)

type TailnetReader interface {
	Current(ctx context.Context) (tailnet.Status, error)
}

// Laptop runs commands on this machine with its own AWS config and
// kubeconfig, as the aws CLI and kubectl would. The laptop and pci sites
// are both one: they differ in the targets they accept and the tailnet they
// need.
type Laptop struct {
	name         run.Site
	tailnet      tailnet.Name
	pci          bool
	tailscale    TailnetReader
	loadResolver func() (run.Resolver, error)
	now          func() time.Time
}

func NewLaptop(ts TailnetReader) *Laptop {
	return &Laptop{name: run.SiteLaptop, tailnet: tailnet.Main, tailscale: ts, loadResolver: run.LoadLocalResolver, now: time.Now}
}

// NewPCI is the site for the PCI account and the clusters on the PCI
// tailnet, with Ben's own profiles and contexts.
func NewPCI(ts TailnetReader) *Laptop {
	return &Laptop{name: run.SitePCI, tailnet: tailnet.PCI, pci: true, tailscale: ts, loadResolver: run.LoadLocalResolver, now: time.Now}
}

func (l *Laptop) Name() run.Site { return l.name }

func (l *Laptop) Tailnet() tailnet.Name { return l.tailnet }

// Resolve reads the configs again each time, so what Ben approves matches
// the files as they are now.
func (l *Laptop) Resolve(
	_ context.Context,
	step run.Step,
	cmd run.Command,
) (run.Resolved, error) {
	if step.Tool == run.ToolScript {
		return run.Resolved{}, nil
	}
	if l.pci {
		if v := step.Classify(cmd); v.Class == pci.Never {
			return run.Resolved{}, validate.Errorf("the pci site never runs this, never table row %s: %s", v.Row, v.Reason)
		}
	}
	resolver, err := l.loadResolver()
	if err != nil {
		return run.Resolved{}, err
	}
	resolved, err := resolver.Resolve(step, cmd)
	if err != nil {
		return run.Resolved{}, err
	}
	if err := l.checkScope(step, resolved); err != nil {
		return run.Resolved{}, err
	}
	return resolved, nil
}

// checkScope keeps PCI targets on the pci site and everything else off it,
// so a site always names what it touches and the tailnet it needs.
func (l *Laptop) checkScope(step run.Step, r run.Resolved) error {
	if isPCI(step, r) == l.pci {
		return nil
	}
	other := run.SitePCI
	if l.pci {
		other = run.SiteLaptop
	}
	switch {
	case step.Tool == run.ToolAWS && l.pci:
		return validate.Errorf("profile %q is in account %s, not the PCI account %s; use site: %s", step.Target.Profile, r.AccountID, pciAccount, other)
	case step.Tool == run.ToolAWS:
		return validate.Errorf("profile %q is in the PCI account %s; use site: %s", step.Target.Profile, r.AccountID, other)
	case l.pci:
		return validate.Errorf("context %q's cluster %s is not on the PCI tailnet; use site: %s", step.Target.Context, r.Server, other)
	default:
		return validate.Errorf("context %q's cluster %s is on the PCI tailnet; use site: %s", step.Target.Context, r.Server, other)
	}
}

func isPCI(step run.Step, r run.Resolved) bool {
	if step.Tool == run.ToolAWS {
		return r.AccountID == pciAccount
	}
	name, ok := tailnet.ForServer(r.Server)
	return ok && name == tailnet.PCI
}

func (l *Laptop) Ready(ctx context.Context) (Status, error) {
	return tailnetReady(ctx, l.tailscale, l.name, l.tailnet), nil
}

// tailnetReady is whether the laptop is on the tailnet a site needs.
func tailnetReady(
	ctx context.Context,
	ts TailnetReader,
	name run.Site,
	need tailnet.Name,
) Status {
	st := Status{Tailnet: need}
	current, err := ts.Current(ctx)
	if err != nil {
		st.Detail = fmt.Sprintf("read the tailnet: %s", err)
		return st
	}
	st.Current = current.Tailnet
	switch {
	case current.Tailnet != need:
		st.Detail = fmt.Sprintf("the laptop is on %s; %s needs %s", current.Tailnet, name, need)
	case !current.Running():
		st.Detail = "Tailscale is " + current.State
	default:
		st.Ready = true
	}
	return st
}

func (l *Laptop) Await(context.Context) error { return nil }

func (l *Laptop) Warning([]run.Command) string { return "" }

// Exec runs the argument list directly, with no shell, in its own process
// group so a Ctrl-C meant for hopper up does not reach it. Cancelling ctx
// kills the group. A script runs in a new directory holding its files.
func (l *Laptop) Exec(
	ctx context.Context,
	cmd run.Command,
	out run.Output,
) (run.ExecResult, error) {
	if len(cmd.Argv) == 0 {
		return run.ExecResult{}, errors.New("exec: empty argument list")
	}
	c := exec.CommandContext(ctx, cmd.Argv[0], cmd.Argv[1:]...)
	if cmd.Tool == run.ToolScript {
		dir, err := run.StageFiles(cmd.Files)
		if err != nil {
			return run.ExecResult{}, err
		}
		defer os.RemoveAll(dir)
		c.Dir = dir
	}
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
