package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"
)

const (
	defaultTimeout = 5 * time.Second
	// appCLI is where the Mac app keeps its CLI when it is not on PATH.
	appCLI = "/Applications/Tailscale.app/Contents/MacOS/Tailscale"
)

type Tailscale struct {
	timeout time.Duration
}

func New() *Tailscale {
	return NewWithTimeout(defaultTimeout)
}

func NewWithTimeout(timeout time.Duration) *Tailscale {
	return &Tailscale{timeout: timeout}
}

type Identity struct {
	LoginName string
	Tags      []string
}

func (i Identity) Tagged() bool {
	return len(i.Tags) > 0
}

// WhoIs identifies the tailnet node and user behind addr (an IP, or IP:port).
func (t *Tailscale) WhoIs(ctx context.Context, addr string) (Identity, error) {
	out, err := t.Run(ctx, "whois", "--json", addr)
	if err != nil {
		return Identity{}, err
	}
	return parseWhoIs(out)
}

func parseWhoIs(out []byte) (Identity, error) {
	var w struct {
		Node *struct {
			Tags []string
		}
		UserProfile *struct {
			LoginName string
		}
	}
	if err := json.Unmarshal(out, &w); err != nil {
		return Identity{}, fmt.Errorf("decode tailscale whois: %w", err)
	}
	if w.Node == nil || w.UserProfile == nil {
		return Identity{}, fmt.Errorf("tailscale whois: no node or user in %s", strings.TrimSpace(string(out)))
	}
	return Identity{LoginName: w.UserProfile.LoginName, Tags: w.Node.Tags}, nil
}

// IPv4 is this node's tailnet IPv4 address.
func (t *Tailscale) IPv4(ctx context.Context) (string, error) {
	out, err := t.Run(ctx, "ip", "-4")
	if err != nil {
		return "", err
	}
	return parseIPv4(out)
}

func parseIPv4(out []byte) (string, error) {
	first, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	ip := net.ParseIP(strings.TrimSpace(first))
	if ip == nil || ip.To4() == nil {
		return "", fmt.Errorf("tailscale ip -4: no IPv4 address in %q", strings.TrimSpace(string(out)))
	}
	return ip.String(), nil
}

type Self struct {
	BackendState string
	DNSName      string
	Tags         []string
}

func (t *Tailscale) Self(ctx context.Context) (Self, error) {
	out, err := t.Run(ctx, "status", "--self", "--peers=false", "--json")
	if err != nil {
		return Self{}, err
	}
	return parseSelf(out)
}

func parseSelf(out []byte) (Self, error) {
	var s struct {
		BackendState string
		Self         *struct {
			DNSName string
			Tags    []string
		}
	}
	if err := json.Unmarshal(out, &s); err != nil {
		return Self{}, fmt.Errorf("decode tailscale status: %w", err)
	}
	self := Self{BackendState: s.BackendState}
	if s.Self != nil {
		self.DNSName = strings.TrimSuffix(s.Self.DNSName, ".")
		self.Tags = s.Self.Tags
	}
	return self, nil
}

func (t *Tailscale) Run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, cliPath(), args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		combined := strings.TrimSpace(stderr.String() + "\n" + stdout.String())
		return nil, fmt.Errorf("tailscale %s: %s: %w", args[0], combined, err)
	}
	return stdout.Bytes(), nil
}

func cliPath() string {
	if path, err := exec.LookPath("tailscale"); err == nil {
		return path
	}
	if _, err := os.Stat(appCLI); err == nil {
		return appCLI
	}
	return "tailscale"
}
