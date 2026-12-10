package run

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/column/hopper/internal/validate"
)

// Resolved is where a step lands: for aws the account and role its profile
// assumes, for kubectl the cluster its context points at, for http the URL.
// A script has no target.
type Resolved struct {
	AccountID   string `json:"account_id,omitempty"`
	AccountName string `json:"account_name,omitempty"`
	Role        string `json:"role,omitempty"`
	Region      string `json:"region,omitempty"`
	Context     string `json:"context,omitempty"`
	Cluster     string `json:"cluster,omitempty"`
	Server      string `json:"server,omitempty"`
	Namespace   string `json:"namespace,omitempty"`
	// URL is where an http step's call goes.
	URL  string `json:"url,omitempty"`
	Repo string `json:"repo,omitempty"`
	Org  string `json:"org,omitempty"`
}

// Resolver resolves targets against one machine's configs. The laptop
// builds it from its own files; a bastion supplies its own later.
type Resolver struct {
	AWS  AWSConfig
	Kube KubeConfig
}

func (r Resolver) Resolve(s Step, c Command) (Resolved, error) {
	switch s.Tool {
	case ToolAWS:
		p, err := r.AWS.profile(s.Target.Profile)
		if err != nil {
			return Resolved{}, err
		}
		return Resolved{AccountID: p.AccountID, AccountName: p.AccountName, Role: p.Role, Region: s.Target.Region}, nil
	case ToolKubectl:
		return r.Kube.resolve(s.Target.Context, c.Namespace)
	case ToolScript:
		return Resolved{}, nil
	case ToolGH:
		return Resolved{Repo: s.Target.Repo}, nil
	case ToolDepot:
		return Resolved{Org: s.Target.Org}, nil
	default:
		return Resolved{}, validate.Errorf("tool %q has no target to resolve", s.Tool)
	}
}

type AWSProfile struct {
	Name      string
	AccountID string
	// AccountName is the first profile in the file, after default, for the
	// same account.
	AccountName string
	Role        string
}

type AWSConfig struct {
	Source   string
	profiles map[string]AWSProfile
}

var (
	accountIDPattern = regexp.MustCompile(`^[0-9]{12}$`)
	roleARNPattern   = regexp.MustCompile(`^arn:aws[a-z-]*:iam::([0-9]{12}):role/(?:.*/)?([^/]+)$`)
)

// ParseAWSConfig reads an AWS CLI config file. A profile resolves only from
// role_arn, or from sso_account_id with sso_role_name; anything else is an
// error when that profile is used, never a guess.
func ParseAWSConfig(source string, data []byte) (AWSConfig, error) {
	sections, order, err := parseINI(data)
	if err != nil {
		return AWSConfig{}, fmt.Errorf("parse %s: %w", source, err)
	}
	profiles := make([]AWSProfile, 0, len(order))
	for _, name := range order {
		profiles = append(profiles, awsProfileFrom(name, sections[name]))
	}
	return newAWSConfig(source, profiles), nil
}

// newAWSConfig names each account after the first profile, other than
// default, that uses it. A repeated profile name keeps its first entry.
func newAWSConfig(source string, profiles []AWSProfile) AWSConfig {
	cfg := AWSConfig{Source: source, profiles: map[string]AWSProfile{}}
	firstName := map[string]string{}
	for _, p := range profiles {
		if _, dup := cfg.profiles[p.Name]; dup {
			continue
		}
		cfg.profiles[p.Name] = p
		if p.AccountID == "" {
			continue
		}
		if prev, seen := firstName[p.AccountID]; !seen || prev == "default" {
			firstName[p.AccountID] = p.Name
		}
	}
	for name, p := range cfg.profiles {
		p.AccountName = firstName[p.AccountID]
		cfg.profiles[name] = p
	}
	return cfg
}

// RemoteResolver resolves against the targets another machine reported: its
// AWS profiles with their accounts and roles, and the names of its kube
// contexts. A profile whose account is not a 12-digit ID resolves to
// nothing. It knows no cluster behind a context, so a kubectl step resolves
// to its context and the namespace it names.
func RemoteResolver(
	source string,
	profiles []AWSProfile,
	contexts []string,
) Resolver {
	checked := make([]AWSProfile, 0, len(profiles))
	for _, p := range profiles {
		if !accountIDPattern.MatchString(p.AccountID) || p.Role == "" {
			p.AccountID, p.Role = "", ""
		}
		checked = append(checked, p)
	}
	kube := KubeConfig{Sources: []string{source}, contexts: map[string]kubeContext{}, namesOnly: true}
	for _, name := range contexts {
		kube.contexts[name] = kubeContext{}
	}
	return Resolver{AWS: newAWSConfig(source, checked), Kube: kube}
}

func awsProfileFrom(name string, keys map[string]string) AWSProfile {
	p := AWSProfile{Name: name}
	if m := roleARNPattern.FindStringSubmatch(keys["role_arn"]); m != nil {
		p.AccountID, p.Role = m[1], m[2]
		return p
	}
	if keys["role_arn"] == "" && accountIDPattern.MatchString(keys["sso_account_id"]) && keys["sso_role_name"] != "" {
		p.AccountID, p.Role = keys["sso_account_id"], keys["sso_role_name"]
	}
	return p
}

func (c AWSConfig) profile(name string) (AWSProfile, error) {
	p, ok := c.profiles[name]
	if !ok {
		return AWSProfile{}, validate.Errorf("profile %q is not in %s", name, c.Source)
	}
	if p.AccountID == "" {
		return AWSProfile{}, validate.Errorf("profile %q in %s names no account: it needs a role_arn like arn:aws:iam::<account>:role/<name>, or sso_account_id and sso_role_name", name, c.Source)
	}
	return p, nil
}

// parseINI returns each profile's keys, by profile name in file order.
// [default] is the profile default; sections other than profiles are
// skipped, as are indented sub-keys.
func parseINI(data []byte) (map[string]map[string]string, []string, error) {
	sections := map[string]map[string]string{}
	var order []string
	var current map[string]string
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for line := 1; scanner.Scan(); line++ {
		raw := scanner.Text()
		text := strings.TrimSpace(raw)
		switch {
		case text == "" || strings.HasPrefix(text, "#") || strings.HasPrefix(text, ";"):
			continue
		case strings.HasPrefix(text, "["):
			name, isProfile, err := sectionName(text)
			if err != nil {
				return nil, nil, fmt.Errorf("line %d: %w", line, err)
			}
			current = nil
			if !isProfile {
				continue
			}
			if _, dup := sections[name]; dup {
				return nil, nil, fmt.Errorf("line %d: profile %q is defined twice", line, name)
			}
			current = map[string]string{}
			sections[name] = current
			order = append(order, name)
		case current == nil || raw[0] == ' ' || raw[0] == '\t':
			continue
		default:
			key, value, ok := strings.Cut(text, "=")
			if !ok {
				return nil, nil, fmt.Errorf("line %d: expected key = value", line)
			}
			current[strings.TrimSpace(key)] = strings.TrimSpace(value)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, nil, fmt.Errorf("read: %w", err)
	}
	return sections, order, nil
}

func sectionName(text string) (string, bool, error) {
	inner, ok := strings.CutSuffix(strings.TrimPrefix(text, "["), "]")
	if !ok {
		return "", false, errors.New("unclosed section header")
	}
	inner = strings.TrimSpace(inner)
	if inner == "default" {
		return "default", true, nil
	}
	if name, ok := strings.CutPrefix(inner, "profile "); ok {
		return strings.TrimSpace(name), true, nil
	}
	return "", false, nil
}

type KubeConfig struct {
	Sources  []string
	contexts map[string]kubeContext
	clusters map[string]string
	// namesOnly is a config known only by its context names.
	namesOnly bool
}

type kubeContext struct {
	Cluster   string `yaml:"cluster"`
	Namespace string `yaml:"namespace"`
}

type kubeFile struct {
	Contexts []struct {
		Name    string      `yaml:"name"`
		Context kubeContext `yaml:"context"`
	} `yaml:"contexts"`
	Clusters []struct {
		Name    string `yaml:"name"`
		Cluster struct {
			Server string `yaml:"server"`
		} `yaml:"cluster"`
	} `yaml:"clusters"`
}

// AddKubeconfig merges one kubeconfig file in. As in kubectl, the first file
// to define a context or cluster wins.
func (k *KubeConfig) AddKubeconfig(source string, data []byte) error {
	var f kubeFile
	if err := yaml.Unmarshal(data, &f); err != nil {
		return fmt.Errorf("parse %s: %w", source, err)
	}
	if k.contexts == nil {
		k.contexts, k.clusters = map[string]kubeContext{}, map[string]string{}
	}
	k.Sources = append(k.Sources, source)
	for _, c := range f.Contexts {
		if _, seen := k.contexts[c.Name]; !seen {
			k.contexts[c.Name] = c.Context
		}
	}
	for _, c := range f.Clusters {
		if _, seen := k.clusters[c.Name]; !seen {
			k.clusters[c.Name] = c.Cluster.Server
		}
	}
	return nil
}

func (k KubeConfig) resolve(context, namespace string) (Resolved, error) {
	c, ok := k.contexts[context]
	if !ok {
		return Resolved{}, validate.Errorf("context %q is not in %s", context, k.describeSources())
	}
	if k.namesOnly {
		return Resolved{Context: context, Namespace: namespace}, nil
	}
	server, ok := k.clusters[c.Cluster]
	if !ok {
		return Resolved{}, validate.Errorf("context %q names cluster %q, which is not in %s", context, c.Cluster, k.describeSources())
	}
	switch {
	case namespace != "":
	case c.Namespace != "":
		namespace = c.Namespace
	default:
		namespace = "default"
	}
	return Resolved{Context: context, Cluster: c.Cluster, Server: server, Namespace: namespace}, nil
}

func (k KubeConfig) describeSources() string {
	if len(k.Sources) == 0 {
		return "any kubeconfig (none was found)"
	}
	return strings.Join(k.Sources, ", ")
}

// LoadLocalResolver reads this machine's AWS config and kubeconfig from the
// places the aws CLI and kubectl read them, so it resolves what they will run.
// A missing file resolves nothing rather than failing.
func LoadLocalResolver() (Resolver, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Resolver{}, fmt.Errorf("find home directory: %w", err)
	}
	awsPath := os.Getenv("AWS_CONFIG_FILE")
	if awsPath == "" {
		awsPath = filepath.Join(home, ".aws", "config")
	}
	data, err := readOptional(awsPath)
	if err != nil {
		return Resolver{}, err
	}
	awsConfig, err := ParseAWSConfig(awsPath, data)
	if err != nil {
		return Resolver{}, err
	}
	kubePaths := filepath.SplitList(os.Getenv("KUBECONFIG"))
	if len(kubePaths) == 0 {
		kubePaths = []string{filepath.Join(home, ".kube", "config")}
	}
	var kube KubeConfig
	for _, path := range kubePaths {
		data, err := readOptional(path)
		if err != nil {
			return Resolver{}, err
		}
		if data == nil {
			continue
		}
		if err := kube.AddKubeconfig(path, data); err != nil {
			return Resolver{}, err
		}
	}
	return Resolver{AWS: awsConfig, Kube: kube}, nil
}

func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return data, nil
}
