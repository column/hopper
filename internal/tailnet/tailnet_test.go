package tailnet

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// fakeCLI answers tailscale commands from a current tailnet and the accounts
// logged in, and records every command.
type fakeCLI struct {
	current  Name
	state    string
	accounts string
	calls    [][]string
	resolves map[string]bool
}

func (f *fakeCLI) run(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	switch {
	case args[0] == "status" && f.current == "":
		return []byte(`{"BackendState": "` + f.state + `", "CurrentTailnet": null}`), nil
	case args[0] == "status":
		return []byte(`{"BackendState": "` + f.state + `", "CurrentTailnet": {"Name": "` + string(f.current) + `", "MagicDNSSuffix": "x.ts.net"}}`), nil
	case slices.Equal(args, []string{"switch", "--list", "--json"}):
		return []byte(f.accounts), nil
	case args[0] == "switch" && args[1] == "caa1":
		f.current = PCI
		return nil, nil
	case args[0] == "switch" && args[1] == "d649":
		f.current = Main
		return nil, nil
	}
	return nil, errors.New("unexpected command")
}

func (f *fakeCLI) lookup(_ context.Context, host string) error {
	if f.resolves[host] {
		return nil
	}
	return errors.New(host + " does not resolve yet")
}

const columnAccounts = `[
  {"id": "caa1", "nickname": "bdoyle@column.com", "tailnet": "_column_pci", "account": "bdoyle@column.com", "selected": false},
  {"id": "d649", "nickname": "bdoyle@column.com", "tailnet": "column.com", "account": "bdoyle@column.com", "selected": true}
]`

func newFake(f *fakeCLI) *Client {
	return &Client{
		run:     f.run,
		lookup:  f.lookup,
		sleep:   func(context.Context, time.Duration) error { return nil },
		poll:    time.Millisecond,
		timeout: 50 * time.Millisecond,
	}
}

func TestCurrentReadsTheTailnetAndState(t *testing.T) {
	f := &fakeCLI{current: Main, state: "Running"}
	st, err := newFake(f).Current(context.Background())
	if err != nil || st.Tailnet != Main || !st.Running() {
		t.Errorf("Current = %+v, %v", st, err)
	}
	if !slices.Equal(f.calls[0], []string{"status", "--json", "--peers=false"}) {
		t.Errorf("ran %q", f.calls[0])
	}
}

func TestCurrentReadsTheSelectedProfileWhenItNeedsALogin(t *testing.T) {
	f := &fakeCLI{state: "NeedsLogin", accounts: `[
  {"id": "caa1", "tailnet": "_column_pci", "selected": true},
  {"id": "d649", "tailnet": "column.com", "selected": false}
]`}
	st, err := newFake(f).Current(context.Background())
	if err != nil || st.Tailnet != PCI || st.Running() {
		t.Errorf("Current = %+v, %v; want the selected profile's tailnet, not running", st, err)
	}
}

func TestSwitchUsesTheAccountIDForTheTailnet(t *testing.T) {
	f := &fakeCLI{current: Main, state: "Running", accounts: columnAccounts}
	ts := newFake(f)
	if err := ts.Switch(context.Background(), PCI); err != nil {
		t.Fatal(err)
	}
	if got := f.calls[len(f.calls)-1]; !slices.Equal(got, []string{"switch", "caa1"}) {
		t.Errorf("switched with %q; want the PCI account's ID", got)
	}
	if err := ts.Switch(context.Background(), "other.com"); err == nil || !strings.Contains(err.Error(), "no logged-in account on other.com") {
		t.Errorf("switch to a tailnet with no account: %v", err)
	}
}

func TestWaitReadyWaitsForTheTailnetAndItsHosts(t *testing.T) {
	f := &fakeCLI{current: PCI, state: "Starting", resolves: map[string]bool{}}
	ts := newFake(f)
	ts.sleep = func(context.Context, time.Duration) error {
		switch {
		case f.state != "Running":
			f.state = "Running"
		default:
			f.resolves["eks-pci-prod-west.tail95b85b.ts.net"] = true
		}
		return nil
	}
	if err := ts.WaitReady(context.Background(), PCI, []string{"eks-pci-prod-west.tail95b85b.ts.net"}); err != nil {
		t.Errorf("WaitReady: %v", err)
	}
}

func TestWaitReadyGivesUpAndSaysWhy(t *testing.T) {
	f := &fakeCLI{current: PCI, state: "Running", resolves: map[string]bool{}}
	err := newFake(f).WaitReady(context.Background(), PCI, []string{"eks-pci-prod-west.tail95b85b.ts.net"})
	if err == nil || !strings.Contains(err.Error(), "eks-pci-prod-west.tail95b85b.ts.net does not resolve yet") {
		t.Errorf("WaitReady = %v; want it to name the host", err)
	}
	f.current = Main
	err = newFake(f).WaitReady(context.Background(), PCI, nil)
	if err == nil || !strings.Contains(err.Error(), "the laptop is on column.com") {
		t.Errorf("WaitReady on the wrong tailnet = %v", err)
	}
}

func TestForServer(t *testing.T) {
	for server, want := range map[string]Name{
		"https://eks-pci-prod-west.tail95b85b.ts.net": PCI,
		"https://eks-staging.tail3d4e4.ts.net:443":    Main,
		"https://ABC.gr7.us-west-2.eks.amazonaws.com": "",
		"tail95b85b.ts.net.evil.com":                  "",
	} {
		got, ok := ForServer(server)
		if got != want || ok != (want != "") {
			t.Errorf("ForServer(%q) = %q, %v; want %q", server, got, ok, want)
		}
	}
}

func TestRecordAndMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "tailnet-switch.json")
	if r, err := LoadRecord(path); r != nil || err != nil {
		t.Fatalf("no record: %+v, %v", r, err)
	}
	if err := SaveRecord(path, Record{From: Main, To: PCI}); err != nil {
		t.Fatal(err)
	}
	if r, err := LoadRecord(path); err != nil || r.From != Main || r.To != PCI {
		t.Errorf("record = %+v, %v", r, err)
	}
	if err := ClearRecord(path); err != nil {
		t.Fatal(err)
	}
	if r, _ := LoadRecord(path); r != nil {
		t.Errorf("record after clear = %+v", r)
	}

	settings := filepath.Join(dir, "settings.json")
	if m, err := LoadMode(settings); m != ModeAsk || err != nil {
		t.Errorf("default mode = %q, %v; want ask", m, err)
	}
	if err := SaveMode(settings, ModeAuto); err != nil {
		t.Fatal(err)
	}
	if m, err := LoadMode(settings); m != ModeAuto || err != nil {
		t.Errorf("mode = %q, %v; want auto", m, err)
	}
}
