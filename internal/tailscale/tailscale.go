package tailscale

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

const defaultTimeout = 5 * time.Second

type Tailscale struct {
	timeout time.Duration
}

func New() *Tailscale {
	return &Tailscale{timeout: defaultTimeout}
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

func (t *Tailscale) Run(ctx context.Context, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "tailscale", args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		combined := strings.TrimSpace(stderr.String() + "\n" + stdout.String())
		return nil, fmt.Errorf("tailscale %s: %s: %w", args[0], combined, err)
	}
	return stdout.Bytes(), nil
}
