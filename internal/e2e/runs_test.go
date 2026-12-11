package e2e

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/column/hopper/internal/testkit/fakeagent"
)

const listScript = `set -euo pipefail
while read -r ns; do
  kubectl --context eks-staging -n "$ns" get deploy -o name
done < namespaces.txt
`

// fakeKubectl answers a get with one deployment named for the namespace,
// and refuses anything else, so the script can only have read.
const fakeKubectl = `#!/bin/sh
while [ $# -gt 0 ]; do
  case "$1" in
    -n) ns=$2; shift 2 ;;
    get) verb=get; shift ;;
    *) shift ;;
  esac
done
[ "$verb" = get ] || { echo "fake kubectl: only get" >&2; exit 1; }
echo "deployment.apps/$ns-api"
`

// runAgent answers "run <file>" by raising it and keeps its brief written.
func runAgent() []fakeagent.Rule {
	return []fakeagent.Rule{
		{When: "run ", Steps: []fakeagent.Step{{Hopper: []string{"run", "-f", "{{rest}}"}}}},
		{When: "Do not end your turn yet: rewrite the task brief", Steps: []fakeagent.Step{{Hopper: []string{
			"brief", "set", "--goal", "Prove runs end to end", "--status", "Raised a run", "--todo", "Read its result",
		}}}},
	}
}

func writeFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, text := range files {
		mode := os.FileMode(0o600)
		if strings.HasPrefix(text, "#!") {
			mode = 0o700
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), mode); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// raise has a new task's agent raise the run in runFile, and returns the
// session and the run's request ID.
func raise(t *testing.T, d *daemon, runFile string) (string, string) {
	t.Helper()
	created := d.hopper("task", "new", "--title", "e2e: "+filepath.Base(runFile), "--dir", t.TempDir())
	m := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if m == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	session := m[1]
	d.waitForEvent("the fake agent starts", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == session
	})
	d.hopper("send", session, "run "+runFile)
	raised := d.waitForEvent("the agent raises the run", func(e event) bool {
		return e.Type == "request.raised" && strings.Contains(e.Detail, "type=run by=agent")
	})
	return session, raised.field("request")
}

// waitForResult returns the prompt that carried the run's result to the agent.
func waitForResult(t *testing.T, d *daemon, id string) string {
	t.Helper()
	var result string
	ok := poll(func() bool {
		entries, err := fakeagent.ReadLog(d.agentLog)
		if err != nil {
			return false
		}
		for _, e := range entries {
			if e.Event == "prompt" && strings.HasPrefix(e.Text, "Your run "+id) {
				result = e.Text
				return true
			}
		}
		return false
	})
	if !ok {
		t.Fatalf("the agent never got the result of %s", id)
	}
	return result
}

// TestScriptRunEndToEnd: an agent raises a script that loops over three
// read-only kubectl calls; the laptop's card shows the script in full with
// its files, never grantable; Ben approves it there; it runs on the laptop
// beside its files and the agent gets the output.
func TestScriptRunEndToEnd(t *testing.T) {
	parallel(t)
	d := startDaemon(t, runAgent()...)
	bin := writeFiles(t, map[string]string{"kubectl": fakeKubectl})
	l := startPageLaptop(t, d, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	dir := writeFiles(t, map[string]string{
		"list.sh":        listScript,
		"namespaces.txt": "api\nbilling\nledger\n",
		"run.yaml": `site: laptop
summary: List the deployments in three staging namespaces
files: [list.sh, namespaces.txt]
steps:
  - title: List the deployments
    tool: script
    file: list.sh
`,
	})
	_, id := raise(t, d, filepath.Join(dir, "run.yaml"))

	shown := l.waitForRun(id)
	step := shown.Steps[0]
	if step.Tool != "script" || step.Script == nil || step.Script.File != "list.sh" || step.Script.Text != listScript {
		t.Fatalf("the card shows %+v; want list.sh in full", step)
	}
	if len(step.Script.Files) != 2 || step.Script.Files[0].Name != "list.sh" || step.Script.Files[1].Name != "namespaces.txt" ||
		step.Script.Files[1].Size != len("api\nbilling\nledger\n") {
		t.Errorf("the card's files = %+v", step.Script.Files)
	}
	if !step.NeverGrantable {
		t.Error("the card does not mark the script never grantable")
	}
	t.Logf("the card's script step:\n%s", step.Script.Text)

	l.page("POST", "/api/runs/"+id+"/approve", map[string]any{"digest": shown.Digest, "steps": []int{1}}, nil)
	result := waitForResult(t, d, id)
	t.Logf("the agent got:\n%s", result)
	for _, want := range []string{
		"Your run " + id + " finished: its step succeeded.",
		"Step 1, bash list.sh: succeeded, exit 0",
		"deployment.apps/api-api\n", "deployment.apps/billing-api\n", "deployment.apps/ledger-api",
	} {
		if !strings.Contains(result, want) {
			t.Errorf("the result is missing %q", want)
		}
	}
}

// TestProxyRunEndToEnd: an agent raises an http step; the card shows the
// method, the full URL and the body; once approved the laptop makes the call
// to a stand-in for internalappsproxy and the agent gets the status and body.
func TestProxyRunEndToEnd(t *testing.T) {
	parallel(t)
	var (
		mu    sync.Mutex
		calls []string
	)
	stub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.RequestURI+" "+string(body))
		mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_, _ = io.WriteString(w, `{"id": 123, "muted": true}`)
	}))
	t.Cleanup(stub.Close)

	d := startDaemon(t, runAgent()...)
	l := startPageLaptop(t, d, "HOPPER_PROXY_URL="+stub.URL)
	dir := writeFiles(t, map[string]string{"run.yaml": `site: proxy
summary: Mute the flapping staging monitor
steps:
  - title: Mute the monitor
    tool: http
    method: POST
    resource: datadog
    path: /api/v1/monitor/123/mute
    body: '{"end": 1765400000}'
`})
	_, id := raise(t, d, filepath.Join(dir, "run.yaml"))

	shown := l.waitForRun(id)
	h := shown.Steps[0].HTTP
	if h == nil || h.Method != "POST" || h.URL != stub.URL+"/resources/datadog/api/v1/monitor/123/mute" || h.Body != `{"end": 1765400000}` {
		t.Fatalf("the card shows %+v", shown.Steps[0])
	}
	mu.Lock()
	before := len(calls)
	mu.Unlock()
	if before != 0 {
		t.Fatalf("the call was made before Ben approved it: %v", calls)
	}

	l.page("POST", "/api/runs/"+id+"/approve", map[string]any{"digest": shown.Digest, "steps": []int{1}}, nil)
	result := waitForResult(t, d, id)
	t.Logf("the agent got:\n%s", result)
	for _, want := range []string{
		"Your run " + id + " finished: its step succeeded.",
		"Step 1, POST /resources/datadog/api/v1/monitor/123/mute: succeeded, exit 0",
		`{"id": 123, "muted": true}`, "HTTP 201 Created",
	} {
		if !strings.Contains(result, want) {
			t.Errorf("the result is missing %q", want)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || calls[0] != `POST /resources/datadog/api/v1/monitor/123/mute {"end": 1765400000}` {
		t.Errorf("the stand-in got %q; want one call", calls)
	}
}
