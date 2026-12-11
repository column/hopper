package e2e

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// grantKubectl logs each call and succeeds, so a test can count the writes
// a grant let through.
const grantKubectl = `#!/bin/sh
echo "kubectl $*" >> "$FAKE_LOG"
echo "ok"
`

const stagingKubeconfig = `clusters:
  - name: eks-staging
    cluster: {server: "https://127.0.0.1:1"}
contexts:
  - name: eks-staging
    context: {cluster: eks-staging}
`

const stagingGrant = `reason: Restart api in staging, then watch it
duration: 30m
scope:
  site: laptop
  tool: kubectl
  context: eks-staging
  namespace: api
  verbs: [rollout]
  kinds: [deployment]
`

const restartRun = `site: laptop
summary: Restart api in staging.
steps:
  - title: Restart api
    tool: kubectl
    target: {context: eks-staging, namespace: api}
    args: [rollout, restart, deploy/api]
`

type pageGrants struct {
	Requests []struct {
		ID     string `json:"id"`
		Digest string `json:"digest"`
		Words  string `json:"words"`
	} `json:"requests"`
	Live []struct {
		ID        string `json:"id"`
		ExpiresAt string `json:"expires_at"`
		MaxRuns   int    `json:"max_runs"`
		Used      int    `json:"used"`
	} `json:"live"`
}

// TestGrantEndToEnd: an agent asks for a grant; Ben approves it on the page,
// shorter and with fewer runs than asked; runs inside it execute with no
// card and their results print inline; the cap stops the next run, which a
// later grant leaves to Ben; a revoke stops the run after a new grant's first.
func TestGrantEndToEnd(t *testing.T) {
	d := startDaemon(t)
	bin := writeFiles(t, map[string]string{"kubectl": grantKubectl})
	dir := writeFiles(t, map[string]string{"kubeconfig": stagingKubeconfig, "grant.yaml": stagingGrant, "run.yaml": restartRun})
	fakeLog := filepath.Join(dir, "kubectl.log")
	l := startPageLaptop(t, d,
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"), "KUBECONFIG="+filepath.Join(dir, "kubeconfig"), "FAKE_LOG="+fakeLog)

	created := d.hopper("task", "new", "--title", "e2e: grant", "--dir", t.TempDir())
	m := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if m == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	agent := []string{"HOPPER_SESSION=" + m[1]}
	approve := func(maxRuns int, duration string) pageGrants {
		t.Helper()
		out, err := d.runAs(agent, "grant", "-f", filepath.Join(dir, "grant.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		id := regexp.MustCompile(`Raised run grant request (\S+):`).FindStringSubmatch(out)
		if id == nil {
			t.Fatalf("hopper grant printed:\n%s", out)
		}
		var g pageGrants
		if !poll(func() bool {
			l.page("GET", "/api/grants", nil, &g)
			return len(g.Requests) == 1 && g.Requests[0].ID == id[1]
		}) {
			t.Fatalf("the page never showed grant request %s: %+v", id[1], g)
		}
		l.page("POST", "/api/grants/requests/"+id[1]+"/approve",
			map[string]any{"digest": g.Requests[0].Digest, "duration": duration, "max_runs": maxRuns}, nil)
		l.page("GET", "/api/grants", nil, &g)
		return g
	}
	granted := func(what string) {
		t.Helper()
		out, err := d.runAs(agent, "run", "-f", filepath.Join(dir, "run.yaml"), "--wait", "2m")
		if err != nil || !strings.Contains(out, "succeeded") {
			t.Fatalf("%s: hopper run --wait printed:\n%s\nerr %v; want the result inline", what, out, err)
		}
	}
	asks := func(what string) string {
		t.Helper()
		out, err := d.runAs(agent, "run", "-f", filepath.Join(dir, "run.yaml"))
		if err != nil {
			t.Fatal(err)
		}
		id := regexp.MustCompile(`Raised run (\S+) `).FindStringSubmatch(out)
		if id == nil {
			t.Fatalf("hopper run printed:\n%s", out)
		}
		if run := l.waitForRun(id[1]); run.Steps[0].State != "awaiting approval" {
			t.Errorf("%s: step is %s; want it waiting for Ben", what, run.Steps[0].State)
		}
		return id[1]
	}

	g := approve(2, "10m")
	if len(g.Live) != 1 || g.Live[0].MaxRuns != 2 {
		t.Fatalf("live grants %+v; want one, capped at 2", g.Live)
	}
	if left := time.Until(mustTime(t, g.Live[0].ExpiresAt)); left > 10*time.Minute || left < 9*time.Minute {
		t.Errorf("the grant has %s left; want the 10 minutes Ben chose, not the 30 asked", left)
	}
	granted("first run under the grant")
	granted("second run under the grant")
	pastCap := asks("a run past the cap")

	g = approve(0, "")
	live := g.Live[len(g.Live)-1]
	granted("first run under the second grant")
	l.page("POST", "/api/grants/"+live.ID+"/revoke", nil, nil)
	asks("a run after the revoke")
	if run := l.waitForRun(pastCap); run.Steps[0].State != "awaiting approval" {
		t.Errorf("the run past the cap is %s; a grant approved after it was raised must leave it to Ben", run.Steps[0].State)
	}

	if n := strings.Count(d.readFile(fakeLog), "rollout restart deploy/api"); n != 3 {
		t.Errorf("kubectl ran %d times; want the 3 granted runs only:\n%s", n, d.readFile(fakeLog))
	}
}

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	at, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		t.Fatal(err)
	}
	return at
}
