package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// pageLaptop is a scratch `hopper up --no-window` paired with the daemon, with
// its own home. Tests drive its page API as the page would.
type pageLaptop struct {
	t      *testing.T
	home   string
	origin string
	secret string
	log    string
}

// startPageLaptop pairs a laptop client with d and runs hopper up with env added
// to its environment.
func startPageLaptop(t *testing.T, d *daemon, env ...string) *pageLaptop {
	t.Helper()
	home, err := os.MkdirTemp("", "hopper-up")
	if err != nil {
		t.Fatal(err)
	}
	l := &pageLaptop{t: t, home: home, log: filepath.Join(home, "up.log")}
	// A scratch $HOME keeps the laptop off the real AWS config and kubeconfig.
	userHome := filepath.Join(home, "user")
	if err := os.Mkdir(userHome, 0o700); err != nil {
		t.Fatal(err)
	}
	upEnv := append(append(scrubbedEnv(), "HOPPER_HOME="+home, "HOME="+userHome), env...)
	pair := exec.Command(hopperBin, "up", "--pair", "http://"+d.addr, "--", d.token)
	pair.Env = upEnv
	if out, err := pair.CombinedOutput(); err != nil {
		t.Fatalf("hopper up --pair: %s: %v", out, err)
	}

	logFile, err := os.Create(l.log)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(hopperBin, "up", "--no-window", "--listen", freeAddr(t))
	cmd.Env = upEnv
	cmd.Stderr = logFile
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatalf("start hopper up: %v", err)
	}
	exited := make(chan struct{})
	pageURL := make(chan string, 1)
	go func() {
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if u, ok := strings.CutPrefix(scanner.Text(), "The page: "); ok {
				pageURL <- u
			}
		}
		_ = cmd.Wait()
		logFile.Close()
		close(exited)
	}()
	t.Cleanup(func() {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("stop hopper up: %v", err)
		}
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			t.Error("hopper up did not stop within 10s of SIGTERM; killing it")
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			t.Logf("hopper up log:\n%s", d.readFile(l.log))
		}
		if err := os.RemoveAll(home); err != nil {
			t.Errorf("remove laptop home: %v", err)
		}
	})

	select {
	case raw := <-pageURL:
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("parse page URL %q: %v", raw, err)
		}
		l.origin, l.secret = u.Scheme+"://"+u.Host, u.Query().Get("key")
	case <-exited:
		t.Fatalf("hopper up exited at start:\n%s", d.readFile(l.log))
	case <-time.After(waitTimeout):
		t.Fatalf("hopper up printed no page link:\n%s", d.readFile(l.log))
	}
	return l
}

// page calls the page's API with its cookie, from its origin, and decodes a
// JSON reply into out.
func (l *pageLaptop) page(
	method, path string,
	body, out any,
) {
	l.t.Helper()
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			l.t.Fatal(err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequest(method, l.origin+path, reader)
	if err != nil {
		l.t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "hopper_up", Value: l.secret})
	req.Header.Set("Origin", l.origin)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := (&http.Client{Timeout: waitTimeout}).Do(req)
	if err != nil {
		l.t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		l.t.Fatalf("%s %s: read: %v", method, path, err)
	}
	if resp.StatusCode != http.StatusOK {
		l.t.Fatalf("%s %s: %s: %s", method, path, resp.Status, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			l.t.Fatalf("%s %s: decode %s: %v", method, path, data, err)
		}
	}
}

// open follows a task's link from the page, as a click opens it in a new
// tab, without following the redirect.
func (l *pageLaptop) open(taskID, link string) (*http.Response, string) {
	l.t.Helper()
	req, err := http.NewRequest("GET", l.origin+"/api/tasks/"+url.PathEscape(taskID)+"/open?"+url.Values{"url": {link}}.Encode(), nil)
	if err != nil {
		l.t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "hopper_up", Value: l.secret})
	c := &http.Client{Timeout: waitTimeout, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Do(req)
	if err != nil {
		l.t.Fatalf("open %s: %v", link, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		l.t.Fatal(err)
	}
	return resp, string(body)
}

// pageRun is a run as the page's card reads it.
type pageRun struct {
	ID     string `json:"id"`
	Digest string `json:"digest"`
	Next   int    `json:"next"`
	Steps  []struct {
		Tool   string   `json:"tool"`
		State  string   `json:"state"`
		Argv   []string `json:"argv"`
		Script *struct {
			File  string `json:"file"`
			Text  string `json:"text"`
			Files []struct {
				Name string `json:"name"`
				Size int    `json:"size"`
			} `json:"files"`
		} `json:"script"`
		HTTP *struct {
			Method string `json:"method"`
			URL    string `json:"url"`
			Body   string `json:"body"`
		} `json:"http"`
		NeverGrantable bool   `json:"never_grantable"`
		Summary        string `json:"summary"`
	} `json:"steps"`
}

// waitForRun waits for the laptop to hold the run awaiting Ben.
func (l *pageLaptop) waitForRun(id string) pageRun {
	l.t.Helper()
	var found pageRun
	ok := poll(func() bool {
		var runs []pageRun
		l.page("GET", "/api/runs", nil, &runs)
		for _, r := range runs {
			if r.ID == id && r.Next == 1 {
				found = r
				return true
			}
		}
		return false
	})
	if !ok {
		l.t.Fatalf("the laptop never held run %s awaiting approval", id)
	}
	return found
}
