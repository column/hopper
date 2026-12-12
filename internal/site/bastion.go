package site

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
	"github.com/column/hopper/internal/validate"
)

const (
	// BastionIdleLimit is D-17: the bastion runs only while it is needed.
	BastionIdleLimit = 10 * time.Minute
	// shortOnTime is when approving warns that the bastion's hour is ending.
	shortOnTime = 5
	// longStepWindow is when a step that can run long, such as a wait or a
	// script, may outlast the bastion's hour.
	longStepWindow = 15
	bastionPoll    = 15 * time.Second
	infoTimeout    = 30 * time.Second
	closeGrace     = 5 * time.Second
	// expiryGrace covers the bastion reporting whole minutes left, rounded
	// down, and clock skew: a lost bastion is only taken to have stopped once
	// its hour is over for certain, so its commands can still be fetched.
	expiryGrace    = 2 * time.Minute
	columnctlLimit = 2 * time.Minute

	infoFile    = "info.json"
	askpassFile = "askpass"
	infoSource  = "the bastion's ~/.aws/config and ~/.kube/config"
)

var (
	// ErrBastionBusy is a start or stop the bastion is in no state for.
	ErrBastionBusy = errors.New("the bastion cannot do that now")
	// ErrBastionDeclined fails a step waiting for a bastion Ben chose not to
	// start.
	ErrBastionDeclined = errors.New("the bastion was not started (Ben chose not to), so this step did not run")
)

type BastionState string

const (
	// BastionDown has no connection and no bastion hopper knows to be up.
	BastionDown     BastionState = "down"
	BastionStarting BastionState = "starting"
	BastionUp       BastionState = "up"
	// BastionLost lost a connection hopper did not close. The bastion and
	// its commands may still be up; reconnecting needs a PIN and touch.
	BastionLost     BastionState = "lost"
	BastionStopping BastionState = "stopping"
)

type BastionStatus struct {
	State BastionState `json:"state"`
	// ExpiresAt is when the bastion's hour ends, as it reported on connect.
	ExpiresAt  time.Time `json:"expires_at,omitzero"`
	IdleStopAt time.Time `json:"idle_stop_at,omitzero"`
	// Queued are approved steps waiting for the bastion to be up.
	Queued int `json:"queued"`
	// Running are commands started on the bastion that have not ended.
	Running int `json:"running"`
	// KnowsTargets is whether hopper has read the bastion's accounts and
	// contexts, which it needs to show a bastion run.
	KnowsTargets bool `json:"knows_targets"`
	// Message is attach's latest line, such as the prompt to touch the key.
	Message string `json:"message,omitempty"`
	// Problem is why the last start, connection or stop went wrong.
	Problem string `json:"problem,omitempty"`
	// PINPrompt is ssh asking for the YubiKey PIN, which Ben enters in the
	// page.
	PINPrompt string `json:"pin_prompt,omitempty"`
}

type BastionConfig struct {
	// Dir holds the bastion's last reported targets and the askpass script.
	Dir string
	// Changed is called with the new status whenever it changes.
	Changed func(BastionStatus)
	// Granted reports whether a grant on the bastion is in force, which
	// keeps it up while idle (D-17). It must not call back into the bastion.
	Granted func() bool
}

// Bastion runs commands on Ben's bastion over one long-lived `columnctl
// bastion attach` (D-2). Starting it costs one PIN and one touch; after that
// every approved step runs over the same connection. It is stopped after
// BastionIdleLimit with nothing queued or running and no grant in force
// (D-17).
type Bastion struct {
	dir         string
	attachArgv  []string
	attachEnv   func(askpassSocket string) ([]string, error)
	stopBastion func(ctx context.Context) error
	lookPath    func(string) (string, error)
	now         func() time.Time
	idleLimit   time.Duration
	changed     func(BastionStatus)
	granted     func() bool
	tasks       sync.WaitGroup

	mu    sync.Mutex
	base  context.Context
	state BastionState
	conn  *attachConn
	// wake is closed and replaced on every change, to wake waiters.
	wake chan struct{}
	// generation counts bastions: it moves on when hopper stops one or its
	// hour ends, after which a command started on it cannot be fetched.
	generation int
	declines   int
	info       *BastionInfo
	expiresAt  time.Time
	queued     int
	running    int
	lastActive time.Time
	message    string
	problem    string
	pin        *pinPrompt
}

func NewBastion(cfg BastionConfig) *Bastion {
	b := &Bastion{
		dir:        cfg.Dir,
		attachArgv: []string{"columnctl", "bastion", "attach"},
		lookPath:   exec.LookPath,
		now:        time.Now,
		idleLimit:  BastionIdleLimit,
		changed:    cfg.Changed,
		granted:    cfg.Granted,
		state:      BastionDown,
		wake:       make(chan struct{}),
	}
	b.attachEnv = b.askpassEnv
	b.stopBastion = stopWithColumnctl
	b.lastActive = b.now()
	b.info = b.loadInfo()
	return b
}

func (b *Bastion) Name() run.Site { return run.SiteBastion }

// Tailnet is empty: the bastion reaches its clusters itself, so no step
// waits for the laptop's tailnet.
func (b *Bastion) Tailnet() tailnet.Name { return "" }

// Ready reports whether an approved step can be taken: it runs now, or
// waits for Ben to start the bastion.
func (b *Bastion) Ready(context.Context) (Status, error) {
	if _, err := b.lookPath(b.attachArgv[0]); err != nil {
		return Status{Detail: fmt.Sprintf("%s is not on PATH, so hopper cannot reach the bastion", b.attachArgv[0])}, nil
	}
	st := b.Status()
	if st.State == BastionUp {
		return Status{Ready: true}, nil
	}
	return Status{Ready: true, Detail: "the bastion is " + string(st.State) + "; approved steps wait until it is started"}, nil
}

// KnowsTargets reports whether hopper has read the bastion's accounts and
// contexts, which it does each time the bastion starts.
func (b *Bastion) KnowsTargets() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.info != nil
}

// Resolve uses the bastion's own targets, from its last report, since on the
// bastion the laptop's profile names mean admin. A script or terraform step has no target.
func (b *Bastion) Resolve(
	_ context.Context,
	step run.Step,
	cmd run.Command,
) (run.Resolved, error) {
	if step.Tool == run.ToolScript || step.Tool == run.ToolTerraform {
		return run.Resolved{}, nil
	}
	b.mu.Lock()
	info := b.info
	b.mu.Unlock()
	if info == nil {
		return run.Resolved{}, validate.Errorf("hopper has not read the bastion's accounts and contexts yet: start the bastion from the page, and this run then shows where each step lands")
	}
	return remoteResolver(info).Resolve(step, cmd)
}

func remoteResolver(info *BastionInfo) run.Resolver {
	profiles := make([]run.AWSProfile, 0, len(info.Profiles))
	for _, p := range info.Profiles {
		profiles = append(profiles, run.AWSProfile{Name: p.Name, AccountID: p.Account, Role: p.Role})
	}
	return run.RemoteResolver(infoSource, profiles, info.KubeContexts)
}

// Await holds an approved step until the bastion is up. It counts as
// queued, which keeps the start card up and the bastion from idling out.
func (b *Bastion) Await(ctx context.Context) error {
	b.mu.Lock()
	if b.state == BastionUp {
		b.mu.Unlock()
		return nil
	}
	b.queued++
	b.lastActive = b.now()
	declines := b.declines
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	defer func() {
		b.mu.Lock()
		b.queued--
		b.lastActive = b.now()
		b.changeLocked()
		b.mu.Unlock()
		b.notify()
	}()
	for {
		b.mu.Lock()
		up, declined, wake := b.state == BastionUp, b.declines != declines, b.wake
		b.mu.Unlock()
		switch {
		case up:
			return nil
		case declined:
			return ErrBastionDeclined
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// longVerbs are kubectl steps that wait on the cluster, and can outlast the
// bastion's hour.
var longVerbs = map[string]bool{"wait": true, "rollout status": true}

// Warning is one short line, only while a bastion is up and its hour is
// near its end for the steps left.
func (b *Bastion) Warning(remaining []run.Command) string {
	b.mu.Lock()
	left, known := b.minutesLeftLocked()
	b.mu.Unlock()
	if !known {
		return ""
	}
	if left < shortOnTime {
		return fmt.Sprintf("The bastion stops in %s; a step still running then is cut off.", minutes(left))
	}
	if left >= longStepWindow {
		return ""
	}
	for _, c := range remaining {
		if what := longStep(c); what != "" {
			return fmt.Sprintf("%s can run long; the bastion stops in %s, and a step still running then is cut off.", what, minutes(left))
		}
	}
	return ""
}

// longStep names a step that can outlast the bastion's hour: a kubectl or
// aws step that waits on the cluster or a stack, a terraform apply, or a
// script, such as one creating a CloudFormation stack.
func longStep(c run.Command) string {
	switch {
	case c.Tool == run.ToolTerraform && c.Action.Verb == run.TerraformApply:
		return "terraform apply"
	case c.Tool == run.ToolKubectl && longVerbs[c.Action.Verb]:
		return "kubectl " + c.Action.Verb
	case c.Tool == run.ToolAWS && c.Action.Operation == "wait":
		return "aws " + c.Action.Service + " wait"
	case c.Tool == run.ToolScript:
		return "A script"
	}
	return ""
}

func minutes(n int) string {
	if n == 1 {
		return "1 minute"
	}
	return fmt.Sprintf("%d minutes", n)
}

// minutesLeftLocked is how long the bastion has, while hopper knows of one.
func (b *Bastion) minutesLeftLocked() (int, bool) {
	if b.expiresAt.IsZero() || (b.state != BastionUp && b.state != BastionLost) {
		return 0, false
	}
	return max(0, int(b.expiresAt.Sub(b.now()).Minutes())), true
}

// Exec starts cmd on the bastion and streams its output until it exits. If
// the connection drops, the command keeps running there: Exec waits for Ben
// to reconnect, then fetches the rest from where it stopped.
func (b *Bastion) Exec(
	ctx context.Context,
	cmd run.Command,
	out run.Output,
) (run.ExecResult, error) {
	if len(cmd.Argv) == 0 {
		return run.ExecResult{}, errors.New("exec: empty argument list")
	}
	id, err := newCommandID()
	if err != nil {
		return run.ExecResult{}, err
	}
	b.track(&b.running, 1)
	defer b.track(&b.running, -1)

	stream := &commandStream{out: out}
	result := run.ExecResult{StartedAt: b.now()}
	generation := -1
	for {
		c, current, err := b.connection(ctx, generation)
		if err != nil {
			result.EndedAt = b.now()
			if ctxErr := ctx.Err(); ctxErr != nil {
				return result, fmt.Errorf("%s stopped: %w", cmd.Argv[0], ctxErr)
			}
			return result, err
		}
		req := attachRequest{Op: opFetch, ID: id, Offset: stream.offsets()}
		if generation < 0 {
			req = attachRequest{Op: opStart, ID: id, Argv: cmd.Argv, Files: cmd.Files}
			generation = current
			slog.Info("bastion command started", "id", id, "argv", run.FormatArgv(cmd.Argv))
		} else {
			slog.Info("bastion command fetched after reconnecting", "id", id, "out", req.Offset.Out, "err", req.Offset.Err)
		}
		sub := c.subscribe(id)
		code, finished, err := b.follow(ctx, c, sub, stream, req)
		c.unsubscribe(id)
		if finished {
			result.ExitCode, result.EndedAt = code, b.now()
			return result, err
		}
	}
}

// connection waits for the bastion to be up and returns its connection. A
// command started on an earlier bastion cannot be followed on this one.
func (b *Bastion) connection(ctx context.Context, generation int) (*attachConn, int, error) {
	for {
		b.mu.Lock()
		state, c, current, wake := b.state, b.conn, b.generation, b.wake
		b.mu.Unlock()
		switch {
		case generation >= 0 && current != generation:
			return nil, 0, fmt.Errorf("%w: the bastion it ran on has stopped", run.ErrOutcomeUnknown)
		case state == BastionUp:
			return c, current, nil
		}
		select {
		case <-wake:
		case <-ctx.Done():
			return nil, 0, ctx.Err()
		}
	}
}

// follow sends req and streams the command's events until it exits, which
// finishes it, or the connection drops, which does not.
func (b *Bastion) follow(
	ctx context.Context,
	c *attachConn,
	sub *subscription,
	stream *commandStream,
	req attachRequest,
) (int, bool, error) {
	if err := c.send(req); err != nil {
		slog.Warn("send to the bastion failed; waiting to reconnect", "id", req.ID, "err", err)
	}
	for {
		select {
		case e := <-sub.events:
			if code, finished, err := stream.apply(e, req.Op); finished {
				return code, true, err
			}
		case <-c.done:
			for {
				select {
				case e := <-sub.events:
					if code, finished, err := stream.apply(e, req.Op); finished {
						return code, true, err
					}
				default:
					return 0, false, nil
				}
			}
		case <-ctx.Done():
			if err := c.send(attachRequest{Op: opKill, ID: req.ID}); err != nil {
				slog.Warn("kill on the bastion", "id", req.ID, "err", err)
			}
			return 0, true, ctx.Err()
		}
	}
}

// commandStream writes one command's output exactly once, however many
// times the bastion sends it. Once a write fails it writes no more, and the
// command ends failed whatever its exit code, so later steps do not run on
// output that was lost.
type commandStream struct {
	out      run.Output
	received streamOffsets
	lost     error
}

func (s *commandStream) offsets() *streamOffsets {
	o := s.received
	return &o
}

func (s *commandStream) apply(e attachEvent, op string) (int, bool, error) {
	switch e.Event {
	case eventOut:
		s.keep(s.out.Stdout, &s.received.Out, e)
	case eventErr:
		s.keep(s.out.Stderr, &s.received.Err, e)
	case eventExit:
		if e.Code == nil {
			return 0, true, fmt.Errorf("%w: %s", run.ErrOutcomeUnknown, e.Error)
		}
		if s.lost != nil {
			return *e.Code, true, fmt.Errorf("it exited with status %d, but hopper lost some of its output: %w", *e.Code, s.lost)
		}
		return *e.Code, true, nil
	case eventError:
		if op == opStart {
			return 0, true, fmt.Errorf("the bastion did not start it: %s", e.Error)
		}
		return 0, true, fmt.Errorf("%w: after reconnecting, the bastion has no record of it (%s); it may never have started", run.ErrOutcomeUnknown, e.Error)
	}
	return 0, false, nil
}

func (s *commandStream) keep(
	w io.Writer,
	have *int64,
	e attachEvent,
) {
	if s.lost != nil {
		return
	}
	if err := s.write(w, have, e); err != nil {
		s.lost = err
		slog.Error("bastion command output lost", "id", e.ID, "err", err)
	}
}

func (s *commandStream) write(
	w io.Writer,
	have *int64,
	e attachEvent,
) error {
	end := e.Offset + int64(len(e.Data))
	if end <= *have {
		return nil
	}
	if e.Offset > *have {
		return fmt.Errorf("the bastion skipped output: it sent byte %d, and hopper has %d", e.Offset, *have)
	}
	if _, err := w.Write(e.Data[*have-e.Offset:]); err != nil {
		return fmt.Errorf("write the command's output: %w", err)
	}
	*have = end
	return nil
}

func (b *Bastion) track(count *int, delta int) {
	b.mu.Lock()
	*count += delta
	b.lastActive = b.now()
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
}

func (b *Bastion) Status() BastionStatus {
	b.mu.Lock()
	defer b.mu.Unlock()
	st := BastionStatus{
		State:        b.state,
		Queued:       b.queued,
		Running:      b.running,
		KnowsTargets: b.info != nil,
		Message:      b.message,
		Problem:      b.problem,
	}
	if b.pin != nil {
		st.PINPrompt = b.pin.text
	}
	if _, known := b.minutesLeftLocked(); known {
		st.ExpiresAt = b.expiresAt
	}
	if (b.state == BastionUp || b.state == BastionLost) && b.queued == 0 && b.running == 0 {
		st.IdleStopAt = b.lastActive.Add(b.idleLimit)
	}
	return st
}

// Start opens a connection, launching the bastion if there is none. ssh asks
// for the PIN through hopper's askpass; Ben then touches the key.
func (b *Bastion) Start() error {
	b.mu.Lock()
	if b.base == nil {
		b.mu.Unlock()
		return fmt.Errorf("%w: hopper up is still starting", ErrBastionBusy)
	}
	switch b.state {
	case BastionStarting, BastionUp, BastionStopping:
		b.mu.Unlock()
		return fmt.Errorf("%w: it is %s", ErrBastionBusy, b.state)
	}
	from := b.state
	b.state, b.message, b.problem = BastionStarting, "", ""
	ctx := b.base
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	slog.Info("bastion starting", "from", from)
	b.tasks.Go(func() { b.connect(ctx, from) })
	return nil
}

func (b *Bastion) connect(ctx context.Context, from BastionState) {
	socket, stopAskpass, err := b.listenAskpass()
	if err != nil {
		b.startFailed(from, err.Error())
		return
	}
	defer stopAskpass()
	env, err := b.attachEnv(socket)
	if err != nil {
		b.startFailed(from, err.Error())
		return
	}
	home, err := os.UserHomeDir()
	if err != nil {
		b.startFailed(from, "find the home directory: "+err.Error())
		return
	}
	c, err := dialAttach(b.attachArgv, env, home, b.attachSaid)
	if err != nil {
		b.startFailed(from, err.Error())
		return
	}
	select {
	case <-c.ready:
	case <-c.done:
		b.startFailed(from, c.endReason())
		return
	case <-ctx.Done():
		c.close(closeGrace)
		return
	}
	info, err := c.info(ctx, infoTimeout)
	if err != nil {
		c.close(closeGrace)
		b.startFailed(from, "the bastion connected but did not describe itself: "+err.Error())
		return
	}
	b.saveInfo(info)
	b.mu.Lock()
	b.conn, b.state, b.info, b.message = c, BastionUp, info, ""
	b.expiresAt = time.Time{}
	if info.MinutesLeft != nil {
		b.expiresAt = b.now().Add(time.Duration(*info.MinutesLeft) * time.Minute)
	}
	b.lastActive = b.now()
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	slog.Info("bastion up", "expires_at", b.Status().ExpiresAt, "commit", info.Commit, "profiles", len(info.Profiles), "contexts", len(info.KubeContexts))
	b.tasks.Go(func() { b.watch(c) })
}

func (b *Bastion) startFailed(from BastionState, reason string) {
	b.mu.Lock()
	b.state, b.problem, b.message = from, reason, ""
	b.lastActive = b.now()
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	slog.Warn("bastion did not start", "reason", reason)
}

// watch marks the connection lost when attach exits without hopper asking.
func (b *Bastion) watch(c *attachConn) {
	<-c.done
	b.mu.Lock()
	if b.conn != c {
		b.mu.Unlock()
		return
	}
	b.conn = nil
	if b.state == BastionStopping || b.base.Err() != nil {
		b.mu.Unlock()
		return
	}
	b.state, b.problem = BastionLost, c.endReason()
	b.lastActive = b.now()
	b.endIfExpiredLocked()
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	slog.Warn("bastion connection lost", "reason", c.endReason())
}

// endIfExpiredLocked forgets a lost bastion whose hour is over: it has
// stopped, and its commands with it.
func (b *Bastion) endIfExpiredLocked() bool {
	if b.state != BastionLost || b.expiresAt.IsZero() || b.now().Before(b.expiresAt.Add(expiryGrace)) {
		return false
	}
	b.state, b.problem, b.expiresAt = BastionDown, "The bastion's hour is up, so it has stopped.", time.Time{}
	b.generation++
	return true
}

func (b *Bastion) attachSaid(line string) {
	b.mu.Lock()
	b.message = line
	b.mu.Unlock()
	b.notify()
}

// Decline fails the steps waiting for the bastion, without starting it.
func (b *Bastion) Decline() {
	b.mu.Lock()
	b.declines++
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	slog.Info("bastion start declined")
}

// Stop closes the connection and stops the bastion, in the background.
func (b *Bastion) Stop() error {
	b.mu.Lock()
	ctx := b.base
	stopping := ctx != nil && (b.state == BastionUp || b.state == BastionLost)
	b.mu.Unlock()
	if !stopping {
		return fmt.Errorf("%w: it is not up", ErrBastionBusy)
	}
	b.tasks.Go(func() { b.stop(ctx, "Ben stopped it") })
	return nil
}

// Run checks every bastionPoll for an idle or expired bastion. When ctx ends
// it closes the connection and leaves the bastion up: commands there keep
// running, and the bastion stops itself within its hour.
func (b *Bastion) Run(ctx context.Context) error {
	b.mu.Lock()
	b.base = ctx
	b.mu.Unlock()
	defer b.tasks.Wait()
	ticker := time.NewTicker(bastionPoll)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			b.mu.Lock()
			c := b.conn
			b.mu.Unlock()
			if c != nil {
				c.close(closeGrace)
			}
			return nil
		case <-ticker.C:
			b.Poll(ctx)
		}
	}
}

// Poll forgets a lost bastion whose hour is over, and stops one that has had
// nothing queued or running for idleLimit and no grant in force.
func (b *Bastion) Poll(ctx context.Context) {
	granted := b.granted != nil && b.granted()
	b.mu.Lock()
	expired := b.endIfExpiredLocked()
	if expired {
		b.changeLocked()
	}
	idle := (b.state == BastionUp || b.state == BastionLost) && !granted &&
		b.queued == 0 && b.running == 0 && b.now().Sub(b.lastActive) >= b.idleLimit
	b.mu.Unlock()
	if expired {
		b.notify()
	}
	if idle {
		b.stop(ctx, fmt.Sprintf("Stopped after %s with nothing to run.", minutes(int(b.idleLimit.Minutes()))))
	}
}

func (b *Bastion) stop(ctx context.Context, reason string) {
	b.mu.Lock()
	if b.state != BastionUp && b.state != BastionLost {
		b.mu.Unlock()
		return
	}
	c := b.conn
	b.state, b.message, b.problem = BastionStopping, "", ""
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	slog.Info("bastion stopping", "reason", reason)
	if c != nil {
		c.close(closeGrace)
	}
	err := b.stopBastion(ctx)
	b.mu.Lock()
	b.conn, b.state, b.expiresAt, b.message = nil, BastionDown, time.Time{}, reason
	b.generation++
	if err != nil {
		b.message, b.problem = "", "hopper could not stop the bastion, so it runs until its hour is up; run `columnctl bastion stop`: "+err.Error()
	}
	b.lastActive = b.now()
	b.changeLocked()
	b.mu.Unlock()
	b.notify()
	if err != nil {
		slog.Error("stop the bastion", "err", err)
		return
	}
	slog.Info("bastion stopped", "reason", reason)
}

// changeLocked wakes everything waiting on the bastion's state.
func (b *Bastion) changeLocked() {
	close(b.wake)
	b.wake = make(chan struct{})
}

func (b *Bastion) notify() {
	if b.changed != nil {
		b.changed(b.Status())
	}
}

func stopWithColumnctl(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, columnctlLimit)
	defer cancel()
	home, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("find the home directory: %w", err)
	}
	cmd := exec.CommandContext(ctx, "columnctl", "bastion", "stop")
	cmd.Dir = home
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("columnctl bastion stop: %s: %w", strings.TrimSpace(cleanTerminalLine(string(out))), err)
	}
	return nil
}

// askpassEnv points ssh at hopper's askpass, which passes the PIN prompt to
// the page over socket: attach runs with no terminal, and
// SSH_ASKPASS_REQUIRE=force makes ssh use askpass for the PIN and the touch
// notice alike.
func (b *Bastion) askpassEnv(socket string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, fmt.Errorf("find the hopper binary for askpass: %w", err)
	}
	path := filepath.Join(b.dir, askpassFile)
	script := "#!/bin/sh\nexec " + shellQuote(exe) + " up askpass --socket " + shellQuote(socket) + " \"$@\"\n"
	if err := client.WritePrivateFile(path, []byte(script)); err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o700); err != nil {
		return nil, fmt.Errorf("chmod %s: %w", path, err)
	}
	return append(os.Environ(), "SSH_ASKPASS="+path, "SSH_ASKPASS_REQUIRE=force"), nil
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// loadInfo reads the targets the bastion last reported. They come from its
// image, so a new bastion reports the same; each step is still resolved
// again against the live bastion before it runs.
func (b *Bastion) loadInfo() *BastionInfo {
	path := filepath.Join(b.dir, infoFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		slog.Warn("read the bastion's last targets", "path", path, "err", err)
		return nil
	}
	var info BastionInfo
	if err := json.Unmarshal(data, &info); err != nil {
		slog.Warn("decode the bastion's last targets", "path", path, "err", err)
		return nil
	}
	info.MinutesLeft = nil
	return &info
}

func (b *Bastion) saveInfo(info *BastionInfo) {
	saved := *info
	saved.MinutesLeft = nil
	data, err := json.Marshal(saved)
	if err == nil {
		err = client.WritePrivateFile(filepath.Join(b.dir, infoFile), data)
	}
	if err != nil {
		slog.Warn("save the bastion's targets", "err", err)
	}
}
