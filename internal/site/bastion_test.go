package site

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
)

const fakeAttachHome = "HOPPER_TEST_ATTACH_HOME"

func TestMain(m *testing.M) {
	if home := os.Getenv(fakeAttachHome); home != "" {
		os.Exit(fakeAttach(home))
	}
	os.Exit(m.Run())
}

// fakeAttach stands in for `columnctl bastion attach`, with no SSH: it runs
// the real far end, `columnctl bastion serve`, here and relays to it. serve
// has its own pipes and process group, so killing this process drops the
// "connection" and leaves serve and its commands running, as on a bastion.
func fakeAttach(home string) int {
	serve := exec.Command("columnctl", "bastion", "serve")
	serve.Env = serveEnv(home)
	serve.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	serve.Stderr = os.Stderr
	in, err := serve.StdinPipe()
	if err != nil {
		return 1
	}
	out, err := serve.StdoutPipe()
	if err != nil {
		return 1
	}
	if err := serve.Start(); err != nil {
		return 1
	}
	go func() {
		_, _ = io.Copy(in, os.Stdin)
		_ = in.Close()
	}()
	_, _ = io.Copy(os.Stdout, out)
	_ = serve.Wait()
	return serve.ProcessState.ExitCode()
}

// realColumnctl opts in to the tests that run this laptop's columnctl as the
// bastion's far end. They are off by default: columnctl updates itself from
// the column checkout when it is behind, which rebuilds Ben's binary and can
// take minutes.
const realColumnctl = "HOPPER_TEST_REAL_COLUMNCTL"

// serveEnv is the environment serve runs in: home as its home, and never a
// self-update.
func serveEnv(home string) []string {
	return append(os.Environ(), "HOME="+home, "COLUMNCTL_NO_UPDATE=1", fakeAttachHome+"=")
}

// requireServe skips unless the run opted in to the real columnctl and it
// has `bastion serve`.
func requireServe(t *testing.T) {
	t.Helper()
	if os.Getenv(realColumnctl) != "1" {
		t.Skipf("runs this laptop's columnctl; set %s=1 to run it", realColumnctl)
	}
	if _, err := exec.LookPath("columnctl"); err != nil {
		t.Skip("columnctl is not on PATH")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "columnctl", "bastion", "serve")
	cmd.Env = serveEnv(t.TempDir())
	out, err := cmd.Output()
	if ctx.Err() != nil {
		t.Fatalf("columnctl bastion serve did not exit when its input ended: %v", err)
	}
	if !bytes.HasPrefix(out, []byte(`{"event":"ready"`)) {
		t.Skipf("columnctl has no bastion serve: %q", out)
	}
}

type bastionHarness struct {
	t       *testing.T
	b       *Bastion
	home    string
	dials   int
	stopped int
	cancel  context.CancelFunc
	done    chan struct{}

	mu  sync.Mutex
	now time.Time
}

func newBastionHarness(t *testing.T, configure ...func(*BastionConfig)) *bastionHarness {
	t.Helper()
	dir, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	h := &bastionHarness{t: t, home: filepath.Join(dir, "bastion-home"), now: time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)}
	if err := os.Mkdir(h.home, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := BastionConfig{Dir: filepath.Join(dir, "hopper")}
	for _, c := range configure {
		c(&cfg)
	}
	h.b = NewBastion(cfg)
	h.b.attachArgv = []string{os.Args[0]}
	h.b.attachEnv = func(string) ([]string, error) {
		h.dials++
		return append(os.Environ(), fakeAttachHome+"="+h.home), nil
	}
	h.b.stopBastion = func(context.Context) error {
		h.stopped++
		return nil
	}
	h.b.now = h.clock
	h.b.lastActive = h.clock()
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel, h.done = cancel, make(chan struct{})
	go func() {
		defer close(h.done)
		if err := h.b.Run(ctx); err != nil {
			t.Errorf("run: %v", err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-h.done
	})
	h.waitFor(func(*Bastion) bool { return h.b.base != nil })
	return h
}

func (h *bastionHarness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *bastionHarness) advance(d time.Duration) {
	h.mu.Lock()
	h.now = h.now.Add(d)
	h.mu.Unlock()
}

func (h *bastionHarness) waitFor(cond func(*Bastion) bool) {
	h.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.b.mu.Lock()
		ok := cond(h.b)
		h.b.mu.Unlock()
		if ok {
			return
		}
		if time.Now().After(deadline) {
			h.t.Fatalf("timed out; status %+v", h.b.Status())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (h *bastionHarness) waitState(state BastionState) {
	h.t.Helper()
	h.waitFor(func(b *Bastion) bool { return b.state == state })
}

func (h *bastionHarness) start() {
	h.t.Helper()
	if err := h.b.Start(); err != nil {
		h.t.Fatal(err)
	}
	h.waitState(BastionUp)
}

type execResult struct {
	result         run.ExecResult
	err            error
	stdout, stderr string
}

// lockedBuffer is written by Exec and read by the test while it runs.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (h *bastionHarness) exec(argv ...string) (<-chan execResult, *lockedBuffer) {
	return h.execCommand(run.Command{Argv: argv})
}

func (h *bastionHarness) execCommand(cmd run.Command) (<-chan execResult, *lockedBuffer) {
	ch := make(chan execResult, 1)
	stdout, stderr := &lockedBuffer{}, &lockedBuffer{}
	go func() {
		res, err := h.b.Exec(context.Background(), cmd, run.Output{Stdout: stdout, Stderr: stderr})
		ch <- execResult{res, err, stdout.String(), stderr.String()}
	}()
	return ch, stdout
}

func wait(t *testing.T, ch <-chan execResult) execResult {
	t.Helper()
	select {
	case r := <-ch:
		return r
	case <-time.After(15 * time.Second):
		t.Fatal("the command did not finish")
		return execResult{}
	}
}

func TestBastionRunsCommandsOverOneConnection(t *testing.T) {
	requireServe(t)
	h := newBastionHarness(t)
	h.start()
	if st := h.b.Status(); !st.KnowsTargets || st.State != BastionUp {
		t.Errorf("status = %+v", st)
	}
	if _, err := os.Stat(filepath.Join(h.b.dir, infoFile)); err != nil {
		t.Errorf("the bastion's targets were not kept: %v", err)
	}

	slow, _ := h.exec("sh", "-c", `for i in 1 2 3; do echo a$i; sleep 0.1; done; echo oops >&2; exit 3`)
	quick, _ := h.exec("sh", "-c", `echo b; echo b-err >&2`)
	literal, _ := h.exec("echo", "$HOME; `id`")

	if r := wait(t, slow); r.err != nil || r.result.ExitCode != 3 || r.stdout != "a1\na2\na3\n" || r.stderr != "oops\n" {
		t.Errorf("slow = %+v", r)
	}
	if r := wait(t, quick); r.err != nil || r.result.ExitCode != 0 || r.stdout != "b\n" || r.stderr != "b-err\n" {
		t.Errorf("quick = %+v", r)
	}
	if r := wait(t, literal); r.stdout != "$HOME; `id`\n" {
		t.Errorf("the argument list went through a shell: %q", r.stdout)
	}
	missing, _ := h.exec("/no/such/tool")
	if r := wait(t, missing); r.err == nil || errors.Is(r.err, run.ErrOutcomeUnknown) {
		t.Errorf("a tool the bastion cannot start: %v; want it failed, not unknown", r.err)
	}
	if h.dials != 1 {
		t.Errorf("dialled %d times; want one connection for every command", h.dials)
	}
}

func TestBastionRunsAScriptBesideItsFiles(t *testing.T) {
	requireServe(t)
	h := newBastionHarness(t)
	h.start()
	files := map[string][]byte{"check.sh": []byte("ls\ncat ids.txt\n"), "ids.txt": []byte("a\nb\n")}
	ch, _ := h.execCommand(run.Command{Tool: run.ToolScript, Argv: []string{"bash", "check.sh"}, Files: files})
	if r := wait(t, ch); r.err != nil || r.result.ExitCode != 0 || r.stdout != "check.sh\nids.txt\na\nb\n" {
		t.Errorf("script = %+v", r)
	}
}

func TestBastionResolvesAScriptBeforeItStarts(t *testing.T) {
	b := NewBastion(BastionConfig{Dir: t.TempDir()})
	got, err := b.Resolve(context.Background(), run.Step{Tool: run.ToolScript, File: "check.sh"}, run.Command{})
	if err != nil || got != (run.Resolved{}) {
		t.Errorf("Resolve = %+v, %v; want a script to need no target", got, err)
	}
}

func TestBastionResumesOutputAfterTheConnectionDrops(t *testing.T) {
	requireServe(t)
	h := newBastionHarness(t)
	h.start()

	ch, stdout := h.exec("sh", "-c", `echo first; sleep 1; echo second; echo late >&2; exit 7`)
	h.waitFor(func(*Bastion) bool { return stdout.String() == "first\n" })
	h.b.mu.Lock()
	attach := h.b.conn.cmd.Process
	h.b.mu.Unlock()
	if err := attach.Kill(); err != nil {
		t.Fatal(err)
	}
	h.waitState(BastionLost)
	if st := h.b.Status(); st.Running != 1 || st.Problem == "" {
		t.Errorf("after the drop: %+v", st)
	}

	h.start()
	r := wait(t, ch)
	if r.err != nil || r.result.ExitCode != 7 || r.stdout != "first\nsecond\n" || r.stderr != "late\n" {
		t.Errorf("after reconnecting = %+v; want the rest of the output once, and the exit code", r)
	}
	if h.dials != 2 {
		t.Errorf("dialled %d times, want 2", h.dials)
	}
}

func TestBastionCommandOnAStoppedBastionEndsUnknown(t *testing.T) {
	requireServe(t)
	h := newBastionHarness(t)
	h.start()
	h.b.mu.Lock()
	h.b.expiresAt = h.clock().Add(30 * time.Minute)
	h.b.mu.Unlock()

	ch, _ := h.exec("sleep", "5")
	h.waitFor(func(b *Bastion) bool { return b.running == 1 })
	h.b.mu.Lock()
	attach := h.b.conn.cmd.Process
	h.b.mu.Unlock()
	if err := attach.Kill(); err != nil {
		t.Fatal(err)
	}
	h.waitState(BastionLost)
	h.advance(30*time.Minute + expiryGrace)
	h.b.Poll(context.Background())

	if r := wait(t, ch); !errors.Is(r.err, run.ErrOutcomeUnknown) {
		t.Errorf("err = %v; want the outcome unknown", r.err)
	}
	if st := h.b.Status(); st.State != BastionDown || !strings.Contains(st.Problem, "hour is up") {
		t.Errorf("status = %+v", st)
	}
	if h.stopped != 0 {
		t.Errorf("stopped %d times; an expired bastion has stopped itself", h.stopped)
	}
}

func TestBastionReconnectsAtTheReportedExpiry(t *testing.T) {
	requireServe(t)
	h := newBastionHarness(t)
	h.start()
	// serve rounds minutes left down, so 0 can mean 59 seconds.
	h.b.mu.Lock()
	h.b.expiresAt = h.clock()
	h.b.mu.Unlock()

	ch, stdout := h.exec("sh", "-c", `echo first; sleep 1; echo second; exit 4`)
	h.waitFor(func(*Bastion) bool { return stdout.String() == "first\n" })
	h.b.mu.Lock()
	attach := h.b.conn.cmd.Process
	h.b.mu.Unlock()
	if err := attach.Kill(); err != nil {
		t.Fatal(err)
	}
	h.waitState(BastionLost)
	h.advance(time.Minute)
	h.b.Poll(context.Background())
	if st := h.b.Status(); st.State != BastionLost {
		t.Fatalf("status = %+v; want it still lost, and its commands recoverable", st)
	}

	h.start()
	if r := wait(t, ch); r.err != nil || r.result.ExitCode != 4 || r.stdout != "first\nsecond\n" {
		t.Errorf("after reconnecting = %+v", r)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("no space left on device") }

func TestBastionCommandWhoseOutputCouldNotBeKeptFails(t *testing.T) {
	var stderr bytes.Buffer
	s := &commandStream{out: run.Output{Stdout: failingWriter{}, Stderr: &stderr}}
	zero := 0
	events := []attachEvent{
		{Event: eventOut, ID: "c", Data: []byte("lost\n")},
		{Event: eventOut, ID: "c", Offset: 5, Data: []byte("after the gap\n")},
		{Event: eventErr, ID: "c", Data: []byte("warn\n")},
	}
	for _, e := range events {
		if _, finished, err := s.apply(e, opStart); finished || err != nil {
			t.Fatalf("apply %+v = finished %t, %v; want it to keep following", e, finished, err)
		}
	}
	code, finished, err := s.apply(attachEvent{Event: eventExit, ID: "c", Code: &zero}, opStart)
	if !finished || code != 0 || err == nil || !strings.Contains(err.Error(), "no space left on device") {
		t.Errorf("exit 0 after lost output = %d, %t, %v; want an error naming the failed write", code, finished, err)
	}
	if errors.Is(err, run.ErrOutcomeUnknown) {
		t.Errorf("err = %v; the command ran to an exit code, so the step fails rather than ends unknown", err)
	}
	if stderr.String() != "" {
		t.Errorf("stderr = %q; want nothing written once output is lost", stderr.String())
	}
}

func TestBastionStopsAfterTenIdleMinutes(t *testing.T) {
	requireServe(t)
	h := newBastionHarness(t)
	h.start()
	if r := wait(t, first(h.exec("true"))); r.err != nil {
		t.Fatal(r.err)
	}

	h.advance(BastionIdleLimit - time.Second)
	h.b.Poll(context.Background())
	if h.b.Status().State != BastionUp || h.stopped != 0 {
		t.Fatalf("stopped before %s idle", BastionIdleLimit)
	}
	h.advance(time.Second)
	h.b.Poll(context.Background())
	if st := h.b.Status(); st.State != BastionDown || h.stopped != 1 || !strings.Contains(st.Message, "nothing to run") {
		t.Errorf("after %s idle: status %+v, stopped %d", BastionIdleLimit, st, h.stopped)
	}
}

func first(ch <-chan execResult, _ *lockedBuffer) <-chan execResult { return ch }

func TestBastionIsNotIdleWhileStepsWaitOrRun(t *testing.T) {
	h := newBastionHarness(t)
	h.b.mu.Lock()
	h.b.state, h.b.queued = BastionLost, 1
	h.b.mu.Unlock()
	h.advance(time.Hour)
	h.b.Poll(context.Background())
	if h.stopped != 0 {
		t.Fatal("stopped a bastion with a step waiting for it")
	}

	h.b.mu.Lock()
	h.b.queued = 0
	h.b.mu.Unlock()
	h.b.Poll(context.Background())
	if st := h.b.Status(); h.stopped != 1 || st.State != BastionDown {
		t.Errorf("status %+v, stopped %d; want a lost, idle bastion stopped", st, h.stopped)
	}
}

func TestBastionStaysUpWhileAGrantIsLive(t *testing.T) {
	var granted atomic.Bool
	granted.Store(true)
	h := newBastionHarness(t, func(cfg *BastionConfig) { cfg.Granted = granted.Load })
	h.b.mu.Lock()
	h.b.state = BastionUp
	h.b.mu.Unlock()
	h.advance(time.Hour)
	h.b.Poll(context.Background())
	if h.stopped != 0 {
		t.Fatal("stopped an idle bastion with a grant live")
	}
	granted.Store(false)
	h.b.Poll(context.Background())
	if st := h.b.Status(); h.stopped != 1 || st.State != BastionDown {
		t.Errorf("status %+v, stopped %d; want it stopped once the grant ended", st, h.stopped)
	}
}

func TestBastionQueuesApprovedStepsUntilStarted(t *testing.T) {
	h := newBastionHarness(t)
	awaited := make(chan error, 1)
	go func() { awaited <- h.b.Await(context.Background()) }()
	h.waitFor(func(b *Bastion) bool { return b.queued == 1 })
	if st := h.b.Status(); st.Queued != 1 || st.State != BastionDown {
		t.Errorf("status = %+v", st)
	}
	h.b.Decline()
	if err := <-awaited; !errors.Is(err, ErrBastionDeclined) {
		t.Errorf("await = %v, want declined", err)
	}
	if st := h.b.Status(); st.Queued != 0 {
		t.Errorf("queued = %d after declining", st.Queued)
	}

	requireServe(t)
	go func() { awaited <- h.b.Await(context.Background()) }()
	h.waitFor(func(b *Bastion) bool { return b.queued == 1 })
	h.start()
	if err := <-awaited; err != nil {
		t.Errorf("await = %v once the bastion is up", err)
	}
}

func TestBastionStartReportsWhatAttachSaid(t *testing.T) {
	h := newBastionHarness(t)
	h.b.attachArgv = []string{"sh", "-c", `echo "Error: your bastion's columnctl doesn't have this yet; it comes with the next bastion image" >&2; exit 1`}
	if err := h.b.Start(); err != nil {
		t.Fatal(err)
	}
	h.waitState(BastionDown)
	if st := h.b.Status(); !strings.Contains(st.Problem, "comes with the next bastion image") {
		t.Errorf("problem = %q", st.Problem)
	}
	if err := h.b.Stop(); !errors.Is(err, ErrBastionBusy) {
		t.Errorf("stop with no bastion = %v", err)
	}
}

func TestBastionResolvesWithItsOwnTargets(t *testing.T) {
	h := newBastionHarness(t)
	aws := run.Step{Tool: run.ToolAWS, Target: run.Target{Profile: "prod", Region: "us-west-2"}}
	if _, err := h.b.Resolve(context.Background(), aws, run.Command{}); err == nil || !strings.Contains(err.Error(), "start the bastion") {
		t.Errorf("resolve before the bastion reported = %v", err)
	}
	h.b.mu.Lock()
	h.b.info = &BastionInfo{
		Profiles: []BastionProfile{
			{Name: "default", Account: "539749253309", Role: "bastion-access"},
			{Name: "prod", Account: "539749253309", Role: "bastion-access"},
		},
		KubeContexts: []string{"eks-prod"},
	}
	h.b.mu.Unlock()

	got, err := h.b.Resolve(context.Background(), aws, run.Command{})
	want := run.Resolved{AccountID: "539749253309", AccountName: "prod", Role: "bastion-access", Region: "us-west-2"}
	if err != nil || got != want {
		t.Errorf("aws = %+v, %v; want %+v", got, err, want)
	}
	kube := run.Step{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-prod"}}
	got, err = h.b.Resolve(context.Background(), kube, run.Command{Namespace: "karpenter"})
	if err != nil || got != (run.Resolved{Context: "eks-prod", Namespace: "karpenter"}) {
		t.Errorf("kubectl = %+v, %v", got, err)
	}
	for _, step := range []run.Step{
		{Tool: run.ToolAWS, Target: run.Target{Profile: "staging", Region: "us-west-2"}},
		{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging"}},
	} {
		if _, err := h.b.Resolve(context.Background(), step, run.Command{}); err == nil || !strings.Contains(err.Error(), "the bastion's") {
			t.Errorf("%+v resolved: %v", step.Target, err)
		}
	}

	h.b.saveInfo(h.b.info)
	again := NewBastion(BastionConfig{Dir: h.b.dir})
	if got, err := again.Resolve(context.Background(), aws, run.Command{}); err != nil || got != want {
		t.Errorf("after a restart = %+v, %v; want the last report kept", got, err)
	}
}

func TestBastionWarnsWhenTimeIsShortOrAStepIsLong(t *testing.T) {
	h := newBastionHarness(t)
	rollout := run.Command{Tool: run.ToolKubectl, Action: run.Action{Verb: "rollout status"}}
	get := run.Command{Tool: run.ToolKubectl, Action: run.Action{Verb: "get"}}
	script := run.Command{Tool: run.ToolScript, Argv: []string{"bash", "apply-all.sh"}}
	stackWait := run.Command{Tool: run.ToolAWS, Action: run.Action{Service: "cloudformation", Operation: "wait"}}
	apply := run.Command{Tool: run.ToolTerraform, Action: run.Action{Verb: run.TerraformApply}}
	plan := run.Command{Tool: run.ToolTerraform, Action: run.Action{Verb: run.TerraformPlan}}
	set := func(state BastionState, left time.Duration) {
		h.b.mu.Lock()
		h.b.state, h.b.expiresAt = state, h.clock().Add(left)
		h.b.mu.Unlock()
	}
	tests := []struct {
		name    string
		state   BastionState
		left    time.Duration
		cmds    []run.Command
		wantHas string
	}{
		{"plenty of time", BastionUp, 30 * time.Minute, []run.Command{get}, ""},
		{"under five minutes", BastionUp, 4*time.Minute + 30*time.Second, []run.Command{get}, "stops in 4 minutes"},
		{"a long step near the end", BastionUp, 12 * time.Minute, []run.Command{get, rollout}, "kubectl rollout status can run long; the bastion stops in 12 minutes"},
		{"a long step with time to spare", BastionUp, 30 * time.Minute, []run.Command{get, rollout}, ""},
		{"a script (a terraform apply) near the end", BastionUp, 8 * time.Minute, []run.Command{script}, "A script can run long; the bastion stops in 8 minutes"},
		{"a stack wait near the end", BastionUp, 10 * time.Minute, []run.Command{stackWait}, "aws cloudformation wait can run long"},
		{"a terraform apply near the end", BastionUp, 14 * time.Minute, []run.Command{plan, apply}, "terraform apply can run long; the bastion stops in 14 minutes"},
		{"a terraform plan near the end", BastionUp, 14 * time.Minute, []run.Command{plan}, ""},
		{"a long step, no bastion up", BastionDown, 0, []run.Command{rollout}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			set(tt.state, tt.left)
			got := h.b.Warning(tt.cmds)
			if (tt.wantHas == "") != (got == "") || !strings.Contains(got, tt.wantHas) {
				t.Errorf("warning = %q, want %q", got, tt.wantHas)
			}
		})
	}
}

func TestStderrLinesDropSpinnerRedrawsAndColour(t *testing.T) {
	scanner := bufio.NewScanner(strings.NewReader("\x1b[32m✓\x1b[0m Started\r⠋ Connecting 2s\r⠙ Connecting 3s\nRunning on bastion-bdoyle\n"))
	scanner.Split(scanTerminalLines)
	var got []string
	for scanner.Scan() {
		if line := cleanTerminalLine(scanner.Text()); line != "" {
			got = append(got, line)
		}
	}
	want := []string{"✓ Started", "⠋ Connecting 2s", "⠙ Connecting 3s", "Running on bastion-bdoyle"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("lines = %q, want %q", got, want)
	}
}

func TestBastionPassesThePINFromThePageToAskpass(t *testing.T) {
	h := newBastionHarness(t)
	socket, stop, err := h.b.listenAskpass()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	ask := func() <-chan string {
		got := make(chan string, 1)
		go func() {
			conn, err := net.Dial("unix", socket)
			if err != nil {
				got <- "dial: " + err.Error()
				return
			}
			defer conn.Close()
			if _, err := io.WriteString(conn, "Enter PIN for ED25519-SK key /Users/x/.ssh/id_bastion: \n"); err != nil {
				got <- "write: " + err.Error()
				return
			}
			line, _ := bufio.NewReader(conn).ReadString('\n')
			got <- line
		}()
		return got
	}

	if err := h.b.EnterPIN("1234"); !errors.Is(err, ErrNoPINPrompt) {
		t.Errorf("a PIN with nothing asking = %v", err)
	}
	got := ask()
	h.waitFor(func(b *Bastion) bool { return b.pin != nil })
	if st := h.b.Status(); !strings.Contains(st.PINPrompt, "Enter PIN for ED25519-SK") {
		t.Errorf("prompt = %q", st.PINPrompt)
	}
	if err := h.b.EnterPIN("1234"); err != nil {
		t.Fatal(err)
	}
	if line := <-got; line != "1234\n" {
		t.Errorf("askpass got %q", line)
	}
	if st := h.b.Status(); st.PINPrompt != "" {
		t.Errorf("prompt still showing after the answer: %q", st.PINPrompt)
	}

	got = ask()
	h.waitFor(func(b *Bastion) bool { return b.pin != nil })
	if err := h.b.EnterPIN(""); err != nil {
		t.Fatal(err)
	}
	if line := <-got; line != "" {
		t.Errorf("a cancelled prompt answered %q", line)
	}
}
