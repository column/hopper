package doctor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	// accessParallelism bounds the access calls in flight: each AWS profile
	// assumes a role, and one at a time takes a minute.
	accessParallelism = 8
	// accessTimeout covers a role assumption and an EKS token before the call.
	accessTimeout = 30 * time.Second
)

// ErrNotDenied marks a must-fail call that got past the policy.
var ErrNotDenied = errors.New("a call the box must be denied was not denied")

// defaultDenied are the texts AWS and Kubernetes print when they refuse a call.
var defaultDenied = []string{"AccessDenied", "is not authorized to perform", "Forbidden"}

// AccessConfig is what `hopper doctor --access` checks: the reads agents on
// the box must have and the calls they must be denied.
type AccessConfig struct {
	// Role is the role every AWS profile must resolve to; empty means
	// devbox-readonly-<user>.
	Role         string   `yaml:"role"`
	AWSProfiles  []string `yaml:"aws_profiles"`
	KubeContexts []string `yaml:"kube_contexts"`
	Reads        []Probe  `yaml:"reads"`
	MustFail     []Probe  `yaml:"must_fail"`
}

// Probe is one command. A read must exit 0. A must-fail call must exit
// non-zero with one of Denied in its output, or one of the defaults.
type Probe struct {
	Name    string   `yaml:"name"`
	Command []string `yaml:"command"`
	Denied  []string `yaml:"denied"`
}

func LoadAccessConfig(path string) (AccessConfig, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return AccessConfig{}, fmt.Errorf("read access config: %w", err)
	}
	return ParseAccessConfig(data)
}

func ParseAccessConfig(data []byte) (AccessConfig, error) {
	var cfg AccessConfig
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&cfg); err != nil {
		return AccessConfig{}, fmt.Errorf("parse access config: %w", err)
	}
	if len(cfg.AWSProfiles) == 0 && len(cfg.KubeContexts) == 0 && len(cfg.Reads) == 0 && len(cfg.MustFail) == 0 {
		return AccessConfig{}, errors.New("parse access config: it checks nothing")
	}
	for _, p := range slices.Concat(cfg.Reads, cfg.MustFail) {
		if p.Name == "" || len(p.Command) == 0 {
			return AccessConfig{}, fmt.Errorf("parse access config: every read and must_fail needs a name and a command (%q)", p.Name)
		}
	}
	return cfg, nil
}

// Access runs the access checks, several at a time, and returns their results
// in the config's order.
func (d *Doctor) Access(ctx context.Context, cfg AccessConfig) []Result {
	role := cfg.Role
	if role == "" {
		role = "devbox-readonly-" + d.cfg.User
	}
	var checks []check
	for _, profile := range cfg.AWSProfiles {
		checks = append(checks, check{"aws " + profile, func(ctx context.Context) (string, error) {
			return d.checkProfile(ctx, profile, role)
		}})
	}
	for _, kctx := range cfg.KubeContexts {
		checks = append(checks, check{"kube " + kctx, func(ctx context.Context) (string, error) {
			return d.checkContext(ctx, kctx)
		}})
	}
	for _, p := range cfg.Reads {
		checks = append(checks, check{"read: " + p.Name, func(ctx context.Context) (string, error) {
			return d.checkRead(ctx, p)
		}})
	}
	for _, p := range cfg.MustFail {
		checks = append(checks, check{"must fail: " + p.Name, func(ctx context.Context) (string, error) {
			return d.checkDenied(ctx, p)
		}})
	}

	results := make([]Result, len(checks))
	sem := make(chan struct{}, accessParallelism)
	var wg sync.WaitGroup
	for i, c := range checks {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			detail, err := c.run(ctx)
			results[i] = Result{Name: c.name, Detail: detail, Err: err}
		})
	}
	wg.Wait()
	return results
}

func (d *Doctor) checkProfile(ctx context.Context, profile, role string) (string, error) {
	out, err := d.accessCommand(ctx, "aws", "--profile", profile, "sts", "get-caller-identity", "--output", "json")
	if err != nil {
		return "", err
	}
	var id struct {
		Account string `json:"Account"`
		Arn     string `json:"Arn"`
	}
	if err := json.Unmarshal(out, &id); err != nil {
		return "", fmt.Errorf("decode sts get-caller-identity: %w", err)
	}
	if !strings.Contains(id.Arn, ":assumed-role/"+role+"/") {
		return "", fmt.Errorf("profile %s is %s, not the %s role", profile, id.Arn, role)
	}
	return id.Account + " as " + role, nil
}

func (d *Doctor) checkContext(ctx context.Context, kctx string) (string, error) {
	out, err := d.accessCommand(ctx, "kubectl", "--context", kctx, "get", "namespaces", "-o", "name")
	if err != nil {
		return "", err
	}
	n := len(strings.Fields(string(out)))
	if n == 0 {
		return "", errors.New("kubectl listed no namespaces")
	}
	return fmt.Sprintf("%d namespaces", n), nil
}

func (d *Doctor) checkRead(ctx context.Context, p Probe) (string, error) {
	out, err := d.accessCommand(ctx, p.Command[0], p.Command[1:]...)
	if err != nil {
		return "", err
	}
	return truncate(firstLine(out), 120), nil
}

// checkDenied never shows the output of a call that succeeded: it may be what
// the box must not see.
func (d *Doctor) checkDenied(ctx context.Context, p Probe) (string, error) {
	out, err := d.accessCommand(ctx, p.Command[0], p.Command[1:]...)
	what := strings.Join(p.Command, " ")
	if err == nil {
		return "", fmt.Errorf("%w: %s SUCCEEDED", ErrNotDenied, what)
	}
	denied := p.Denied
	if len(denied) == 0 {
		denied = defaultDenied
	}
	text := string(out) + "\n" + err.Error()
	for _, s := range denied {
		if strings.Contains(text, s) {
			return "denied (" + s + ")", nil
		}
	}
	return "", fmt.Errorf("%w: %s failed, but not as a denial, so it got past the policy: %s", ErrNotDenied, what, truncate(err.Error(), 300))
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// accessEnv is the environment without anything that would make a call use
// other credentials, another config or another kubeconfig than the box's own:
// every AWS_ variable but the region, and KUBECONFIG.
func accessEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		if name == "KUBECONFIG" || strings.HasPrefix(name, "AWS_") && name != "AWS_REGION" && name != "AWS_DEFAULT_REGION" {
			continue
		}
		env = append(env, kv)
	}
	return env
}

func runAccessCommand(ctx context.Context, name string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, accessTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = "/"
	cmd.Env = accessEnv()
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		if output := strings.TrimSpace(out.String()); output != "" {
			return out.Bytes(), fmt.Errorf("%s: %s: %w", name, output, err)
		}
		return out.Bytes(), fmt.Errorf("%s: %w", name, err)
	}
	return out.Bytes(), nil
}
