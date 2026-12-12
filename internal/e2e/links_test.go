package e2e

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/testkit/fakeagent"
)

// TestLinks: a task's agent adds a link with hopper link, relabels it by
// adding it again, removes it with hopper link rm, and cannot link the
// daemon's own port. The task detail the page reads follows each step.
func TestLinks(t *testing.T) {
	parallel(t)
	d := startDaemon(t,
		fakeagent.Rule{When: "link ", Steps: []fakeagent.Step{{Hopper: []string{"link", "{{rest}}"}}}},
		fakeagent.Rule{When: "relabel ", Steps: []fakeagent.Step{{Hopper: []string{"link", "{{rest}}", "--label", "Dev server"}}}},
		fakeagent.Rule{When: "unlink ", Steps: []fakeagent.Step{{Hopper: []string{"link", "rm", "{{rest}}"}}}},
		fakeagent.Rule{When: "Do not end your turn yet: rewrite the task brief", Steps: []fakeagent.Step{{Hopper: []string{
			"brief", "set", "--next", "Ship it", "--goal", "Link the dev server", "--status", "Working on links",
		}}}},
	)
	created := d.hopper("task", "new", "--title", "e2e: links", "--dir", t.TempDir())
	taskID := regexp.MustCompile(`Created (task_\S+):`).FindStringSubmatch(created)
	sessionID := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if taskID == nil || sessionID == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	task, session := taskID[1], sessionID[1]
	d.waitForEvent("the fake agent reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == session
	})

	const dev = "http://localhost:3000/app"
	turn := 0
	step := func(prompt string) {
		t.Helper()
		turn++
		d.hopper("send", session, prompt)
		d.waitForEvent(fmt.Sprintf("turn %d ends", turn), func(e event) bool {
			return e.Type == "session.turn_ended" && e.field("session") == session && e.field("turn") == fmt.Sprint(turn)
		})
	}
	type link struct {
		URL    string `json:"url"`
		Text   string `json:"text"`
		Source string `json:"source"`
	}
	links := func() []link {
		t.Helper()
		var detail struct {
			Links []link `json:"links"`
		}
		d.http("GET", "/v1/tasks/"+task, nil, &detail)
		return detail.Links
	}

	step("link " + dev)
	if got, want := links(), []link{{dev, "box:3000/app", "agent"}}; !slices.Equal(got, want) {
		t.Errorf("after adding: links = %+v, want %+v", got, want)
	}
	step("relabel " + dev)
	if got, want := links(), []link{{dev, "Dev server", "agent"}}; !slices.Equal(got, want) {
		t.Errorf("after relabelling: links = %+v, want %+v", got, want)
	}
	step("link http://" + d.addr + "/v1/view")
	step("unlink " + dev)
	if got := links(); len(got) != 0 {
		t.Errorf("after removing: links = %+v, want none", got)
	}

	var linkEvents []string
	for _, e := range d.events() {
		if e.Task == task && strings.HasPrefix(e.Type, "link.") {
			linkEvents = append(linkEvents, e.Type+" "+e.Detail)
		}
	}
	want := []string{
		"link.set url=" + dev + ` label="" session=` + session,
		"link.set url=" + dev + ` label="Dev server" session=` + session,
		"link.removed url=" + dev + " session=" + session,
	}
	if !slices.Equal(linkEvents, want) {
		t.Errorf("link events:\n%s\nwant:\n%s", strings.Join(linkEvents, "\n"), strings.Join(want, "\n"))
	}
	entries, err := fakeagent.ReadLog(d.agentLog)
	if err != nil {
		t.Fatal(err)
	}
	own := slices.IndexFunc(entries, func(e fakeagent.Entry) bool {
		return e.Event == "hopper" && slices.Equal(e.Argv, []string{"link", "http://" + d.addr + "/v1/view"})
	})
	if own < 0 || entries[own].Err == "" {
		t.Errorf("linking the daemon's own port did not fail: %+v", entries[max(own, 0)])
	}
}

// TestBoxLinksOpenThroughHopperUp: an agent links a dev server that binds
// only 127.0.0.1 on the box. The page's link sends the browser to a laptop
// port hopper up forwards to it through the daemon. A port the task never
// linked is refused, and the forward stops once the agent removes the link.
func TestBoxLinksOpenThroughHopperUp(t *testing.T) {
	parallel(t)
	d := startDaemon(t,
		fakeagent.Rule{When: "relabel ", Steps: []fakeagent.Step{{Hopper: []string{"link", "{{rest}}", "--label", "Dev server"}}}},
		fakeagent.Rule{When: "unlink ", Steps: []fakeagent.Step{{Hopper: []string{"link", "rm", "{{rest}}"}}}},
		fakeagent.Rule{When: "Do not end your turn yet: rewrite the task brief", Steps: []fakeagent.Step{{Hopper: []string{
			"brief", "set", "--next", "Ship it", "--goal", "Show the dev server", "--status", "Linked it",
		}}}},
	)
	devLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dev := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "dev server on the box: %s", r.URL.Path)
	})}
	go func() { _ = dev.Serve(devLn) }()
	t.Cleanup(func() { _ = dev.Close() })
	devPort := devLn.Addr().(*net.TCPAddr).Port
	devURL := fmt.Sprintf("http://127.0.0.1:%d/hello", devPort)

	created := d.hopper("task", "new", "--title", "e2e: box links", "--dir", t.TempDir())
	taskID := regexp.MustCompile(`Created (task_\S+):`).FindStringSubmatch(created)
	sessionID := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if taskID == nil || sessionID == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	task, session := taskID[1], sessionID[1]
	d.waitForEvent("the fake agent reports SessionStart", func(e event) bool {
		return e.Type == "session.started" && e.field("session") == session
	})
	turn := 0
	step := func(prompt string) {
		t.Helper()
		turn++
		d.hopper("send", session, prompt)
		d.waitForEvent(fmt.Sprintf("turn %d ends", turn), func(e event) bool {
			return e.Type == "session.turn_ended" && e.field("session") == session && e.field("turn") == fmt.Sprint(turn)
		})
	}
	step("relabel " + devURL)
	var detail struct {
		Links []struct {
			URL     string `json:"url"`
			Text    string `json:"text"`
			BoxPort int    `json:"box_port"`
		} `json:"links"`
	}
	d.http("GET", "/v1/tasks/"+task, nil, &detail)
	if len(detail.Links) != 1 || detail.Links[0].BoxPort != devPort || detail.Links[0].Text != "Dev server" {
		t.Fatalf("links = %+v, want the dev server on box port %d", detail.Links, devPort)
	}

	l := startPageLaptop(t, d)
	resp, body := l.open(task, devURL)
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("open the dev server link: %s %s", resp.Status, body)
	}
	where, err := url.Parse(resp.Header.Get("Location"))
	// localhost, not the page's 127.0.0.1, so the app is not sent the page's cookie.
	if err != nil || where.Hostname() != "localhost" || where.Path != "/hello" || where.Port() == "" {
		t.Fatalf("redirected to %q, want the dev server's path on a laptop port of localhost", resp.Header.Get("Location"))
	}
	t.Logf("box:%d opens at %s", devPort, where)
	if got := fetch(t, where.String()); got != "dev server on the box: /hello" {
		t.Errorf("through the forward: %q", got)
	}

	other, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	unlinked := fmt.Sprintf("http://localhost:%d/", other.Addr().(*net.TCPAddr).Port)
	if resp, body := l.open(task, unlinked); resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "has no link to box:") {
		t.Errorf("a port the task never linked: %s %s", resp.Status, body)
	}
	daemonPort := d.addr[strings.LastIndex(d.addr, ":")+1:]
	if resp, body := l.open(task, "http://localhost:"+daemonPort+"/v1/view"); resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "hopper's own") {
		t.Errorf("the daemon's own port: %s %s", resp.Status, body)
	}

	step("unlink " + devURL)
	d.waitFor("the laptop stops forwarding the unlinked port", func() bool {
		c := http.Client{Timeout: time.Second}
		resp, err := c.Get(where.String())
		if err != nil {
			return true
		}
		resp.Body.Close()
		return false
	})
	if resp, body := l.open(task, devURL); resp.StatusCode != http.StatusBadGateway || !strings.Contains(body, "has no link to box:") {
		t.Errorf("opening it once unlinked: %s %s", resp.Status, body)
	}
}

func fetch(t *testing.T, u string) string {
	t.Helper()
	resp, err := (&http.Client{Timeout: waitTimeout}).Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}
