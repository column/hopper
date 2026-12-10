package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/column/hopper/internal/testkit/fakeagent"
	"github.com/column/hopper/internal/testkit/fakecrit"
	"github.com/column/hopper/internal/testkit/fakegh"
	"github.com/column/hopper/internal/testkit/gitorigin"
	"github.com/column/hopper/internal/testkit/tmuxtest"
)

const (
	waitTimeout = 20 * time.Second
	// requiredEnv makes a missing tmux fail the tests rather than skip them.
	// `make proof` sets it.
	requiredEnv = "HOPPER_E2E_REQUIRED"
)

// slots caps how many tests run at once, whatever -parallel is: each runs a
// daemon and agents, and too many on a busy machine miss waitTimeout.
var slots = make(chan struct{}, 4)

// parallel runs the test in parallel with the others, at most cap(slots) at a
// time.
func parallel(t *testing.T) {
	t.Parallel()
	slots <- struct{}{}
	t.Cleanup(func() { <-slots })
}

var (
	hopperBin, fakeAgentBin string
	// binDir holds the binaries, the fake gh among them; it goes first on
	// every scratch daemon's PATH, so no test reaches real GitHub.
	binDir      string
	tmuxServers atomic.Int64
)

func TestMain(m *testing.M) {
	cleanupTmux, err := tmuxtest.Isolate()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := gitorigin.Isolate(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	dir, err := os.MkdirTemp("", "hopper-e2e-bin")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binDir = dir
	hopperBin = filepath.Join(dir, "hopper")
	if out, err := exec.Command("go", "build", "-tags", "hopper_e2e", "-o", hopperBin, "github.com/column/hopper/cmd/hopper").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "build hopper: %s: %v\n", out, err)
		os.Exit(1)
	}
	if fakeAgentBin, err = fakeagent.Build(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := fakegh.Build(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	// crit on a scratch daemon's PATH is the fake, which needs FAKECRIT_DIR.
	if _, err := fakecrit.Build(dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	code := m.Run()
	cleanupTmux()
	os.RemoveAll(dir)
	os.Exit(code)
}

// daemon is a scratch `hopper daemon` with its own home, HTTP port and tmux
// server, running the fake agent as Claude and as Codex.
type daemon struct {
	t    *testing.T
	home string
	// userHome is the daemon's $HOME, where Codex skills go; codexHome is its $CODEX_HOME.
	userHome   string
	codexHome  string
	addr       string
	tmuxServer string
	agentLog   string
	daemonLog  string
	env        []string
	token      string
	gh         *fakegh.Fake
	exited     chan struct{}
}

func requireTmux(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("tmux"); err == nil {
		return
	}
	if os.Getenv(requiredEnv) != "" {
		t.Fatal("tmux is not installed, and the end-to-end tests need it")
	}
	t.Skip("tmux is not installed")
}

// setup is what a test's scratch daemon runs with.
type setup struct {
	// rules are the fake agent's, in both dialects.
	rules []fakeagent.Rule
	// config is the daemon's config file; empty is the defaults.
	config string
	// args are flags added to the daemon's, and env its environment's.
	args []string
	env  []string
	// gh is the fake GitHub the daemon's gh answers from; nil is an empty one.
	gh *fakegh.Fake
}

func startDaemon(t *testing.T, rules ...fakeagent.Rule) *daemon {
	t.Helper()
	return startDaemonWith(t, setup{rules: rules})
}

func startDaemonWith(t *testing.T, s setup) *daemon {
	t.Helper()
	requireTmux(t)
	// macOS caps unix socket paths at 104 bytes, which t.TempDir() can exceed.
	home, err := os.MkdirTemp("", "hopper")
	if err != nil {
		t.Fatalf("make home: %v", err)
	}
	d := &daemon{
		t:          t,
		home:       home,
		addr:       freeAddr(t),
		tmuxServer: fmt.Sprintf("hopper-e2e-%d-%d", os.Getpid(), tmuxServers.Add(1)),
		agentLog:   filepath.Join(home, "fakeagent.log"),
		daemonLog:  filepath.Join(home, "daemon.log"),
		exited:     make(chan struct{}),
		gh:         s.gh,
	}
	if d.gh == nil {
		d.gh = fakegh.New(t, "column/hopper")
	}
	// Claude trust entries, Codex hooks and Codex skills go to scratch
	// directories, not the user's ~/.claude.json, ~/.codex or ~/.agents.
	claudeConfig := filepath.Join(home, "claude-config")
	d.userHome = filepath.Join(home, "user")
	d.codexHome = filepath.Join(home, "codex")
	for _, dir := range []string{claudeConfig, d.userHome} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	d.env = append(scrubbedEnv(), d.gh.Env(), "HOPPER_HOME="+home, "CLAUDE_CONFIG_DIR="+claudeConfig, "HOME="+d.userHome, "CODEX_HOME="+d.codexHome)
	d.env = append(d.env, s.env...)
	configPath := filepath.Join(home, "config.yaml")
	if s.config != "" {
		if err := os.WriteFile(configPath, []byte(s.config), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	harnessFlags := make([]string, 0, 4)
	for _, dialect := range []fakeagent.Dialect{fakeagent.Claude, fakeagent.Codex} {
		script := fakeagent.Script{Dialect: dialect, Hopper: hopperBin, Log: d.agentLog, Rules: s.rules}
		scriptPath := filepath.Join(home, "fakeagent-"+string(dialect)+".json")
		if err := script.Write(scriptPath); err != nil {
			t.Fatal(err)
		}
		harnessFlags = append(harnessFlags, "--harness", string(dialect)+"="+fakeAgentBin+" --script "+scriptPath)
	}

	logFile, err := os.Create(d.daemonLog)
	if err != nil {
		t.Fatal(err)
	}
	args := append([]string{"daemon", "--dev", "--listen", d.addr, "--tmux-server", d.tmuxServer, "--config", configPath}, append(harnessFlags, s.args...)...)
	cmd := exec.Command(hopperBin, args...)
	cmd.Env = d.env
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	if err := cmd.Start(); err != nil {
		t.Fatalf("start daemon: %v", err)
	}
	go func() {
		_ = cmd.Wait()
		logFile.Close()
		close(d.exited)
	}()
	t.Cleanup(func() { d.stop(cmd) })

	d.waitFor("the daemon answers on its socket", func() bool {
		select {
		case <-d.exited:
			t.Fatalf("the daemon exited at start:\n%s", d.readFile(d.daemonLog))
		default:
		}
		_, err := d.run("events", "--limit", "1")
		return err == nil
	})
	d.token = strings.TrimSpace(strings.SplitN(d.hopper("pair"), "\n", 2)[0])
	return d
}

func (d *daemon) stop(cmd *exec.Cmd) {
	t := d.t
	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Errorf("stop daemon: %v", err)
	}
	select {
	case <-d.exited:
	case <-time.After(10 * time.Second):
		t.Error("the daemon did not stop within 10s of SIGTERM; killing it")
		_ = cmd.Process.Kill()
		<-d.exited
	}
	if t.Failed() {
		t.Logf("daemon log:\n%s", d.readFile(d.daemonLog))
		t.Logf("fake agent log:\n%s", d.readFile(d.agentLog))
	}
	// tmux can leave its socket file behind after kill-server.
	socket, socketErr := exec.Command("tmux", "-L", d.tmuxServer, "display-message", "-p", "#{socket_path}").Output()
	out, err := exec.Command("tmux", "-L", d.tmuxServer, "kill-server").CombinedOutput()
	if err != nil && !strings.Contains(string(out), "no server running") && !strings.Contains(string(out), "error connecting") {
		t.Errorf("kill tmux server %s: %s: %v", d.tmuxServer, out, err)
	}
	if path := strings.TrimSpace(string(socket)); socketErr == nil && path != "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Errorf("remove tmux socket: %v", err)
		}
	}
	if err := os.RemoveAll(d.home); err != nil {
		t.Errorf("remove home: %v", err)
	}
}

// scrubbedEnv is this process's environment without anything that would tie
// the scratch daemon to a real hopper, Claude or Codex session, to the
// user's home, or to real Linear or GitHub; gh on its PATH is the fake.
func scrubbedEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch {
		case name == "HOPPER_HOME", name == "HOPPER_SESSION", name == "CLAUDE_CONFIG_DIR", name == "CODEX_HOME", name == "HOME",
			name == "TMUX", name == "TMUX_PANE", name == "LINEAR_API_KEY", name == "GH_TOKEN", name == "GITHUB_TOKEN",
			name == fakegh.StateEnv:
		case name == "PATH":
			env = append(env, "PATH="+binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
		default:
			env = append(env, kv)
		}
	}
	return env
}

func freeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	defer ln.Close()
	return ln.Addr().String()
}

func (d *daemon) run(args ...string) (string, error) {
	return d.runAs(nil, args...)
}

// runAs runs the CLI with env added, such as HOPPER_SESSION to speak as an
// agent.
func (d *daemon) runAs(env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), waitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, hopperBin, args...)
	cmd.Env = append(slices.Clone(d.env), env...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return stdout.String(), fmt.Errorf("hopper %s: %s: %w", strings.Join(args, " "), strings.TrimSpace(stderr.String()), err)
	}
	return stdout.String(), nil
}

// hopper runs the CLI against the scratch daemon and returns its output.
func (d *daemon) hopper(args ...string) string {
	d.t.Helper()
	out, err := d.run(args...)
	if err != nil {
		d.t.Fatal(err)
	}
	return out
}

// http calls the daemon's HTTP API with the pairing token and decodes a JSON
// reply into out.
func (d *daemon) http(
	method, path string,
	body, out any,
) {
	d.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			d.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, "http://"+d.addr+path, reader)
	if err != nil {
		d.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: waitTimeout}
	resp, err := client.Do(req)
	if err != nil {
		d.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		d.t.Fatalf("%s %s: read: %v", method, path, err)
	}
	if resp.StatusCode != http.StatusOK {
		d.t.Fatalf("%s %s: %s: %s", method, path, resp.Status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			d.t.Fatalf("%s %s: decode %s: %v", method, path, data, err)
		}
	}
}

// event is one row of `hopper events`.
type event struct {
	Seq    int64
	Type   string
	Task   string
	Detail string
}

// field returns the value of key=value in the event's detail.
func (e event) field(key string) string {
	for _, word := range strings.Fields(e.Detail) {
		if v, ok := strings.CutPrefix(word, key+"="); ok {
			return v
		}
	}
	return ""
}

func (e event) String() string {
	return fmt.Sprintf("%d %s %s", e.Seq, e.Type, e.Detail)
}

// events parses `hopper events`, a table whose columns line up under its header.
func (d *daemon) events() []event {
	d.t.Helper()
	out := d.hopper("events", "--limit", "1000")
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	header := lines[0]
	typeAt, taskAt, detailAt := strings.Index(header, "TYPE"), strings.Index(header, "TASK"), strings.Index(header, "DETAIL")
	if typeAt < 0 || taskAt < 0 || detailAt < 0 {
		d.t.Fatalf("unexpected hopper events header %q", header)
	}
	cell := func(line string, from, to int) string {
		if from >= len(line) {
			return ""
		}
		if to < 0 || to > len(line) {
			to = len(line)
		}
		return strings.TrimSpace(line[from:to])
	}
	var events []event
	for _, line := range lines[1:] {
		seq, err := strconv.ParseInt(strings.Fields(line)[0], 10, 64)
		if err != nil {
			d.t.Fatalf("parse event %q: %v", line, err)
		}
		events = append(events, event{
			Seq:    seq,
			Type:   cell(line, typeAt, taskAt),
			Task:   cell(line, taskAt, detailAt),
			Detail: cell(line, detailAt, -1),
		})
	}
	return events
}

func (d *daemon) waitFor(what string, cond func() bool) {
	d.t.Helper()
	if !poll(cond) {
		d.t.Fatalf("timed out after %s waiting until %s", waitTimeout, what)
	}
}

func poll(cond func() bool) bool {
	deadline := time.Now().Add(waitTimeout)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(50 * time.Millisecond)
	}
	return true
}

// waitForEvent returns the first event that matches.
func (d *daemon) waitForEvent(what string, match func(event) bool) event {
	d.t.Helper()
	var (
		found event
		seen  []event
	)
	ok := poll(func() bool {
		seen = d.events()
		for _, e := range seen {
			if match(e) {
				found = e
				return true
			}
		}
		return false
	})
	if !ok {
		var lines []string
		for _, e := range seen {
			lines = append(lines, fmt.Sprintf("%s | task %s", e, e.Task))
		}
		d.t.Fatalf("timed out after %s waiting until %s; hopper events:\n%s", waitTimeout, what, strings.Join(lines, "\n"))
	}
	return found
}

func (d *daemon) readFile(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Sprintf("(%v)", err)
	}
	return string(data)
}

func (d *daemon) pane(session string) string {
	out, err := exec.Command("tmux", "-L", d.tmuxServer, "capture-pane", "-p", "-t", "="+session+":").CombinedOutput()
	if err != nil {
		return fmt.Sprintf("(capture-pane: %s: %v)", out, err)
	}
	return string(out)
}
