// Package tailnet reads and switches the Tailscale tailnet this laptop is on,
// through the tailscale CLI. A switch is laptop-wide: everything else on the
// laptop that uses the tailnet drops with it.
package tailnet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
	"time"

	"github.com/column/hopper/internal/tailscale"
)

type Name string

const (
	Main Name = "column.com"
	PCI  Name = "_column_pci"
)

// dnsSuffixes are the tailnets' MagicDNS suffixes, which say which tailnet a
// host such as a cluster's API proxy is on.
var dnsSuffixes = map[Name]string{
	Main: "tail3d4e4.ts.net",
	PCI:  "tail95b85b.ts.net",
}

// ForServer is the tailnet a server URL or host name is reached over, if it
// is on one.
func ForServer(server string) (Name, bool) {
	host := Host(server)
	for name, suffix := range dnsSuffixes {
		if strings.HasSuffix(host, "."+suffix) {
			return name, true
		}
	}
	return "", false
}

// Host is the host name of a server URL, or the server itself if it is not
// a URL.
func Host(server string) string {
	if u, err := url.Parse(server); err == nil && u.Hostname() != "" {
		return strings.ToLower(u.Hostname())
	}
	return strings.ToLower(strings.TrimSuffix(server, "."))
}

const (
	commandTimeout = 30 * time.Second
	lookupTimeout  = 2 * time.Second
	readyPoll      = 500 * time.Millisecond
	readyTimeout   = time.Minute
	stateRunning   = "Running"
)

type Status struct {
	Tailnet Name `json:"tailnet,omitempty"`
	// State is Tailscale's backend state: Running, Stopped, NeedsLogin...
	State string `json:"state"`
}

func (s Status) Running() bool { return s.State == stateRunning }

type Client struct {
	run     func(ctx context.Context, args ...string) ([]byte, error)
	lookup  func(ctx context.Context, host string) error
	sleep   func(ctx context.Context, d time.Duration) error
	poll    time.Duration
	timeout time.Duration
}

func New() *Client {
	return &Client{
		run:     tailscale.NewWithTimeout(commandTimeout).Run,
		lookup:  hostLookup,
		sleep:   sleepCtx,
		poll:    readyPoll,
		timeout: readyTimeout,
	}
}

func (t *Client) Current(ctx context.Context) (Status, error) {
	out, err := t.run(ctx, "status", "--json", "--peers=false")
	if err != nil {
		return Status{}, err
	}
	var status struct {
		BackendState   string
		CurrentTailnet *struct{ Name string }
	}
	if err := json.Unmarshal(out, &status); err != nil {
		return Status{}, fmt.Errorf("decode tailscale status: %w", err)
	}
	st := Status{State: status.BackendState}
	if status.CurrentTailnet != nil {
		st.Tailnet = Name(status.CurrentTailnet.Name)
		return st, nil
	}
	accounts, err := t.accounts(ctx)
	if err != nil {
		return Status{}, err
	}
	for _, a := range accounts {
		if a.Selected {
			st.Tailnet = Name(a.Tailnet)
		}
	}
	return st, nil
}

type account struct {
	ID       string `json:"id"`
	Tailnet  string `json:"tailnet"`
	Selected bool   `json:"selected"`
}

// accounts are the logged-in Tailscale profiles. A profile that needs a
// login has no current tailnet in its status, so its tailnet comes from
// here.
func (t *Client) accounts(ctx context.Context) ([]account, error) {
	out, err := t.run(ctx, "switch", "--list", "--json")
	if err != nil {
		return nil, err
	}
	var accounts []account
	if err := json.Unmarshal(out, &accounts); err != nil {
		return nil, fmt.Errorf("decode tailscale switch --list: %w", err)
	}
	return accounts, nil
}

// Switch changes to the logged-in account on the named tailnet, by its ID,
// since one account can be on several tailnets.
func (t *Client) Switch(ctx context.Context, name Name) error {
	accounts, err := t.accounts(ctx)
	if err != nil {
		return err
	}
	for _, a := range accounts {
		if Name(a.Tailnet) == name {
			_, err := t.run(ctx, "switch", a.ID)
			return err
		}
	}
	return fmt.Errorf("tailscale has no logged-in account on %s; log in to it once with the Tailscale app", name)
}

// WaitReady waits until the laptop is on the tailnet with Tailscale running
// and every host resolves.
func (t *Client) WaitReady(
	ctx context.Context,
	name Name,
	hosts []string,
) error {
	deadline := time.Now().Add(t.timeout)
	for {
		why := t.notReady(ctx, name, hosts)
		if why == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not ready on %s after %s: %s", name, t.timeout, why)
		}
		if err := t.sleep(ctx, t.poll); err != nil {
			return fmt.Errorf("wait for %s: %w", name, err)
		}
	}
}

func (t *Client) notReady(
	ctx context.Context,
	name Name,
	hosts []string,
) string {
	st, err := t.Current(ctx)
	switch {
	case err != nil:
		return err.Error()
	case st.Tailnet != name:
		return fmt.Sprintf("the laptop is on %s", st.Tailnet)
	case !st.Running():
		return "Tailscale is " + st.State
	}
	if err := t.Resolve(ctx, hosts); err != nil {
		return err.Error()
	}
	return ""
}

// Resolve checks each host resolves now, and says which does not.
func (t *Client) Resolve(ctx context.Context, hosts []string) error {
	for _, host := range hosts {
		if err := t.lookup(ctx, host); err != nil {
			return err
		}
	}
	return nil
}

var hostLookup = lookupHost

func lookupHost(ctx context.Context, host string) error {
	ctx, cancel := context.WithTimeout(ctx, lookupTimeout)
	defer cancel()
	if _, err := net.DefaultResolver.LookupHost(ctx, host); err != nil {
		var dnsErr *net.DNSError
		if errors.As(err, &dnsErr) {
			return fmt.Errorf("%s does not resolve yet: %s", host, dnsErr.Err)
		}
		return fmt.Errorf("resolve %s: %w", host, err)
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
