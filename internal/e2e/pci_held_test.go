package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

// page is the hopper up page as Ben's browser holds it: the session cookie
// from the launch link, and the page's own Origin on every write.
type page struct {
	t      *testing.T
	origin string
	client *http.Client
}

func (l *laptop) openPage(t *testing.T, d *daemon) *page {
	t.Helper()
	var launch string
	d.waitFor("hopper up to print the page", func() bool {
		m := regexp.MustCompile(`The page: (\S+)`).FindStringSubmatch(d.readFile(l.upLog))
		if m != nil {
			launch = m[1]
		}
		return m != nil
	})
	u, err := url.Parse(launch)
	if err != nil {
		t.Fatal(err)
	}
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	p := &page{t: t, origin: u.Scheme + "://" + u.Host, client: &http.Client{
		Jar:           jar,
		Timeout:       waitTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	resp, err := p.client.Get(launch)
	if err != nil {
		t.Fatalf("open the launch link: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther {
		t.Fatalf("launch link: %s", resp.Status)
	}
	return p
}

// call sends a request from the page, with its Origin when fromPage, and
// decodes a 200 reply into out. It returns the status code.
func (p *page) call(method, path string, fromPage bool, body, out any) int {
	p.t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			p.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, p.origin+path, reader)
	if err != nil {
		p.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if fromPage {
		req.Header.Set("Origin", p.origin)
	}
	resp, err := p.client.Do(req)
	if err != nil {
		p.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		p.t.Fatal(err)
	}
	if resp.StatusCode == http.StatusOK && out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			p.t.Fatalf("%s %s: decode %s: %v", method, path, data, err)
		}
	}
	return resp.StatusCode
}

// read reads a finished stream from the page, such as a step's output.
func (p *page) read(path string) string {
	p.t.Helper()
	resp, err := p.client.Get(p.origin + path)
	if err != nil {
		p.t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		p.t.Fatalf("GET %s: %v", path, err)
	}
	return string(data)
}

func (p *page) mustCall(method, path string, body, out any) {
	p.t.Helper()
	if code := p.call(method, path, true, body, out); code != http.StatusOK {
		p.t.Fatalf("%s %s from the page: %d", method, path, code)
	}
}

type tailnetView struct {
	Current  string          `json:"current"`
	Switched json.RawMessage `json:"switched"`
	Pending  *struct {
		NeedsClick bool `json:"needs_click"`
	} `json:"pending"`
	Held     int      `json:"held"`
	HeldRuns []string `json:"held_runs"`
}

func (p *page) tailnet() tailnetView {
	p.t.Helper()
	var v tailnetView
	p.mustCall(http.MethodGet, "/api/tailnet", nil, &v)
	return v
}

func (p *page) waitHeld(d *daemon, runs ...string) {
	d.t.Helper()
	d.waitFor("the reads to be held", func() bool {
		v := p.tailnet()
		return v.Held == len(runs) && slices.Equal(slices.Sorted(slices.Values(v.HeldRuns)), slices.Sorted(slices.Values(runs)))
	})
}

func (p *page) waitSwitchedBack(d *daemon, l *laptop) {
	d.t.Helper()
	d.waitFor("the switch back to column.com", func() bool {
		v := p.tailnet()
		return len(v.Switched) == 0 && strings.TrimSpace(d.readFile(filepath.Join(l.home, "tailnet"))) == "column.com"
	})
}

func newSession(t *testing.T, d *daemon, title string) string {
	t.Helper()
	created := d.hopper("task", "new", "--title", title, "--dir", t.TempDir())
	m := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if m == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	return m[1]
}

func (d *daemon) mustRaise(session, yaml string, flags ...string) (string, string) {
	d.t.Helper()
	id, out, err := d.raise(session, yaml, flags...)
	if err != nil {
		d.t.Fatal(err)
	}
	return id, out
}

const askKubeStep = "  - {title: A step, tool: kubectl, target: {context: eks-pci-prod-west, namespace: kube-system}, args: [get, configmaps]}\n"

// TestPCIHeldReads: allowlisted kubectl reads wait for the PCI tailnet and
// never switch to it, and --wait says so at once. Ben's key, from the page
// only, runs every held read in one batch and switches back. A PCI run Ben
// approves carries a held read along. In auto mode a held read still waits.
func TestPCIHeldReads(t *testing.T) {
	parallel(t)
	d := startDaemon(t)
	session := newSession(t, d, "e2e: pci held reads")
	l := startLaptop(t, d, map[string]any{"url": "http://" + d.addr, "token": d.token, "pci_allowlist": true})
	p := l.openPage(t, d)

	start := time.Now()
	first, out := d.mustRaise(session, pciRunFile(allowKubeStep), "--wait", "5m")
	if !strings.Contains(out, "is held on Ben's laptop") || time.Since(start) > time.Minute {
		t.Fatalf("hopper run --wait returned after %s with:\n%s\nwant the held note at once", time.Since(start), out)
	}
	second, _ := d.mustRaise(session, pciRunFile(allowKubeStep))
	p.waitHeld(d, first, second)
	time.Sleep(2 * time.Second)
	if log := d.readFile(l.fakeLog); strings.Contains(log, "kubectl") || strings.Contains(log, "tailscale switch pci") {
		t.Fatalf("fake tools log:\n%s\nwant no kubectl and no switch while the reads are held", log)
	}

	if code := p.call(http.MethodPost, "/api/tailnet/release-held", false, nil, nil); code != http.StatusForbidden {
		t.Errorf("the key without the page's Origin: %d, want 403", code)
	}
	p.mustCall(http.MethodPost, "/api/tailnet/release-held", nil, nil)
	for _, id := range []string{first, second} {
		d.waitForEvent("the released read to succeed", func(e event) bool { return runState(e, id, "succeeded") })
	}
	p.waitSwitchedBack(d, l)
	checkBatches(t, d.readFile(l.fakeLog), 1, 2)

	carried, _ := d.mustRaise(session, pciRunFile(allowKubeStep))
	p.waitHeld(d, carried)
	asked, _ := d.mustRaise(session, pciRunFile(askKubeStep))
	var st struct {
		Digest string `json:"digest"`
	}
	d.waitFor("the asked run to show on the page", func() bool {
		return p.call(http.MethodGet, "/api/runs/"+asked, false, nil, &st) == http.StatusOK && st.Digest != ""
	})
	p.mustCall(http.MethodPost, "/api/runs/"+asked+"/approve", map[string]any{"digest": st.Digest, "steps": []int{1}}, nil)
	d.waitFor("the switch to PCI to wait for Ben's click", func() bool {
		v := p.tailnet()
		return v.Pending != nil && v.Pending.NeedsClick
	})
	p.mustCall(http.MethodPost, "/api/tailnet/switch", map[string]any{"tailnet": "_column_pci"}, nil)
	for _, id := range []string{asked, carried} {
		d.waitForEvent("the approved run and the read it carries to succeed", func(e event) bool { return runState(e, id, "succeeded") })
	}
	p.waitSwitchedBack(d, l)
	checkBatches(t, d.readFile(l.fakeLog), 2, 4)

	p.mustCall(http.MethodPost, "/api/tailnet/mode", map[string]any{"mode": "auto"}, nil)
	waiting, _ := d.mustRaise(session, pciRunFile(allowKubeStep))
	p.waitHeld(d, waiting)
	time.Sleep(2 * time.Second)
	checkBatches(t, d.readFile(l.fakeLog), 2, 4)
	if states := d.runStates(waiting); slices.Contains(states, "running") {
		t.Errorf("the held read went %v in auto mode; want it still held", states)
	}
}

// checkBatches checks the fake tools log for the switches to PCI and back,
// and that every kubectl read ran on PCI.
func checkBatches(t *testing.T, log string, switches, reads int) {
	t.Helper()
	if to, back := strings.Count(log, "tailscale switch pci"), strings.Count(log, "tailscale switch main"); to != switches || back != switches {
		t.Errorf("fake tools log:\n%s\nswitched to PCI %d and back %d times, want %d", log, to, back, switches)
	}
	if n, on := strings.Count(log, "kubectl "), strings.Count(log, " on _column_pci\n"); n != reads || on != reads {
		t.Errorf("fake tools log:\n%s\n%d kubectl reads, %d on PCI; want %d, all on PCI", log, n, on, reads)
	}
}

// TestTripwire: a pci read whose output holds a Luhn-valid card number
// reaches the agent as the withheld note, and Ben's page still has it.
func TestTripwire(t *testing.T) {
	parallel(t)
	d := startDaemon(t)
	session := newSession(t, d, "e2e: tripwire")
	l := startLaptop(t, d, map[string]any{"url": "http://" + d.addr, "token": d.token, "pci_allowlist": true})
	p := l.openPage(t, d)
	if err := os.WriteFile(filepath.Join(l.home, "aws-out"), []byte(`{"note": "card 4111 1111 1111 1111"}`+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	id, out := d.mustRaise(session, pciRunFile(allowAWSStep), "--wait", "2m")
	if !strings.Contains(out, "output withheld on the laptop") || strings.Contains(out, "4111") {
		t.Fatalf("hopper run --wait printed:\n%s\nwant the withheld note and no card number", out)
	}
	var st struct {
		Steps []struct {
			Withheld bool `json:"withheld"`
		} `json:"steps"`
	}
	p.mustCall(http.MethodGet, "/api/runs/"+id, nil, &st)
	if len(st.Steps) != 1 || !st.Steps[0].Withheld {
		t.Errorf("the page shows %+v; want the step withheld from the agent", st.Steps)
	}
	if output := p.read("/api/runs/" + id + "/steps/1/output"); !strings.Contains(output, "4111 1111 1111 1111") {
		t.Errorf("the page's output stream:\n%s\nwant the full output for Ben", output)
	}
}
