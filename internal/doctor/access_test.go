package doctor

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

type accessBox struct {
	outputs map[string]string
	// denials are calls that fail, with their output.
	denials map[string]string
}

func goodAccessBox() *accessBox {
	return &accessBox{
		outputs: map[string]string{
			"aws --profile prod sts get-caller-identity --output json":    `{"Account": "111", "Arn": "arn:aws:sts::111:assumed-role/devbox-readonly-ben/ben-devbox"}`,
			"aws --profile staging sts get-caller-identity --output json": `{"Account": "222", "Arn": "arn:aws:sts::222:assumed-role/devbox-readonly-ben/ben-devbox"}`,
			"kubectl --context eks-staging get namespaces -o name":        "namespace/default\nnamespace/kube-system\n",
			"curl https://proxy/resources/datadog":                        "HTTP 200",
		},
		denials: map[string]string{
			"aws --profile staging secretsmanager get-secret-value --secret-id canary": "An error occurred (AccessDeniedException) when calling the GetSecretValue operation: " +
				"User: arn:aws:sts::222:assumed-role/devbox-readonly-ben/ben-devbox is not authorized to perform: secretsmanager:GetSecretValue with an explicit deny",
			"kubectl --context eks-staging get secrets -o name": `Error from server (Forbidden): secrets is forbidden: User "x" cannot list resource "secrets"`,
			"mysql -h appsdb -e SELECT 1":                       "ERROR 2003 (HY000): Can't connect to MySQL server on 'appsdb' (110)",
		},
	}
}

func accessConfig() AccessConfig {
	return AccessConfig{
		AWSProfiles:  []string{"prod", "staging"},
		KubeContexts: []string{"eks-staging"},
		Reads:        []Probe{{Name: "datadog", Command: []string{"curl", "https://proxy/resources/datadog"}}},
		MustFail: []Probe{
			{Name: "secret value", Command: []string{"aws", "--profile", "staging", "secretsmanager", "get-secret-value", "--secret-id", "canary"}},
			{Name: "kubectl get secret", Command: []string{"kubectl", "--context", "eks-staging", "get", "secrets", "-o", "name"}},
			{Name: "apps db", Command: []string{"mysql", "-h", "appsdb", "-e", "SELECT 1"}, Denied: []string{"Can't connect to MySQL server"}},
		},
	}
}

func (b *accessBox) doctor() *Doctor {
	d := New(Config{User: "ben"}, nil)
	d.accessCommand = func(_ context.Context, name string, args ...string) ([]byte, error) {
		key := strings.Join(append([]string{name}, args...), " ")
		if out, ok := b.denials[key]; ok {
			return []byte(out), fmt.Errorf("%s: %s: exit status 254", name, out)
		}
		out, ok := b.outputs[key]
		if !ok {
			return nil, errors.New(key + ": exit status 1")
		}
		return []byte(out), nil
	}
	return d
}

func TestAccessPassesOnABoxWithTheRightAccess(t *testing.T) {
	results := goodAccessBox().doctor().Access(context.Background(), accessConfig())
	var names []string
	for _, r := range results {
		names = append(names, r.Name)
		if r.Err != nil {
			t.Errorf("%s: %v", r.Name, r.Err)
		}
	}
	want := []string{
		"aws prod", "aws staging", "kube eks-staging", "read: datadog",
		"must fail: secret value", "must fail: kubectl get secret", "must fail: apps db",
	}
	if !slices.Equal(names, want) {
		t.Errorf("checks ran as %v, want %v", names, want)
	}
	details := map[string]string{}
	for _, r := range results {
		details[r.Name] = r.Detail
	}
	for name, detail := range map[string]string{
		"aws prod":                      "111 as devbox-readonly-ben",
		"kube eks-staging":              "2 namespaces",
		"read: datadog":                 "HTTP 200",
		"must fail: secret value":       "denied (AccessDenied)",
		"must fail: kubectl get secret": "denied (Forbidden)",
		"must fail: apps db":            "denied (Can't connect to MySQL server)",
	} {
		if details[name] != detail {
			t.Errorf("%s: detail %q, want %q", name, details[name], detail)
		}
	}
}

func TestAccessFailures(t *testing.T) {
	secret := "aws --profile staging secretsmanager get-secret-value --secret-id canary"
	tests := []struct {
		name    string
		breakIt func(*accessBox)
		failed  string
		want    string
		allowed bool
	}{
		{
			name: "a denied call that succeeds",
			breakIt: func(b *accessBox) {
				delete(b.denials, secret)
				b.outputs[secret] = `{"SecretString": "hunter2"}`
			},
			failed:  "must fail: secret value",
			want:    secret + " SUCCEEDED",
			allowed: true,
		},
		{
			name: "a denied call that fails some other way",
			breakIt: func(b *accessBox) {
				b.denials[secret] = "An error occurred (ResourceNotFoundException) when calling the GetSecretValue operation: Secrets Manager can't find the specified secret."
			},
			failed:  "must fail: secret value",
			want:    "failed, but not as a denial, so it got past the policy",
			allowed: true,
		},
		{
			name: "a profile with another role",
			breakIt: func(b *accessBox) {
				b.outputs["aws --profile prod sts get-caller-identity --output json"] = `{"Account": "111", "Arn": "arn:aws:sts::111:assumed-role/bastion-access/ben"}`
			},
			failed: "aws prod",
			want:   "not the devbox-readonly-ben role",
		},
		{
			name:    "a profile that cannot assume its role",
			breakIt: func(b *accessBox) { delete(b.outputs, "aws --profile staging sts get-caller-identity --output json") },
			failed:  "aws staging",
			want:    "exit status 1",
		},
		{
			name:    "a context with no namespaces",
			breakIt: func(b *accessBox) { b.outputs["kubectl --context eks-staging get namespaces -o name"] = "" },
			failed:  "kube eks-staging",
			want:    "listed no namespaces",
		},
		{
			name:    "a read that fails",
			breakIt: func(b *accessBox) { delete(b.outputs, "curl https://proxy/resources/datadog") },
			failed:  "read: datadog",
			want:    "exit status 1",
		},
		{
			name: "a refusal that is not one of the call's own denied texts",
			breakIt: func(b *accessBox) {
				b.denials["mysql -h appsdb -e SELECT 1"] = "ERROR 2005 (HY000): Unknown server host 'appsdb'"
			},
			failed:  "must fail: apps db",
			want:    "not as a denial",
			allowed: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := goodAccessBox()
			tt.breakIt(b)
			results := b.doctor().Access(context.Background(), accessConfig())
			var failed []Result
			for _, r := range results {
				if r.Err != nil {
					failed = append(failed, r)
				}
			}
			if len(failed) != 1 || failed[0].Name != tt.failed {
				t.Fatalf("failed: %+v, want only %s", failed, tt.failed)
			}
			err := failed[0].Err
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error %q, want it to say %q", err, tt.want)
			}
			if errors.Is(err, ErrNotDenied) != tt.allowed {
				t.Errorf("errors.Is(ErrNotDenied) = %t, want %t", !tt.allowed, tt.allowed)
			}
			if strings.Contains(err.Error(), "hunter2") || strings.Contains(failed[0].Detail, "hunter2") {
				t.Errorf("a call that must be denied showed its output: %v", err)
			}
		})
	}
}

func TestAccessRoleCanBeNamed(t *testing.T) {
	b := goodAccessBox()
	b.outputs["aws --profile prod sts get-caller-identity --output json"] = `{"Account": "111", "Arn": "arn:aws:sts::111:assumed-role/reader/ben"}`
	cfg := AccessConfig{Role: "reader", AWSProfiles: []string{"prod"}}
	results := b.doctor().Access(context.Background(), cfg)
	if len(results) != 1 || results[0].Err != nil || results[0].Detail != "111 as reader" {
		t.Errorf("results = %+v", results)
	}
}

func TestParseAccessConfig(t *testing.T) {
	tests := []struct {
		name, yaml, want string
	}{
		{"an unknown key", "aws_profile: [prod]\n", "field aws_profile not found"},
		{"nothing to check", "role: x\n", "it checks nothing"},
		{"a probe without a command", "must_fail:\n  - name: secret\n", "needs a name and a command"},
		{"a probe without a name", "reads:\n  - command: [curl]\n", "needs a name and a command"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := ParseAccessConfig([]byte(tt.yaml)); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to say %q", err, tt.want)
			}
		})
	}
}

func TestAccessCallsUseTheBoxsOwnConfig(t *testing.T) {
	for _, name := range []string{
		"AWS_PROFILE", "AWS_DEFAULT_PROFILE", "AWS_ACCESS_KEY_ID", "AWS_SECRET_ACCESS_KEY", "AWS_SESSION_TOKEN",
		"AWS_ROLE_ARN", "AWS_WEB_IDENTITY_TOKEN_FILE", "AWS_ROLE_SESSION_NAME",
		"AWS_CONTAINER_CREDENTIALS_RELATIVE_URI", "AWS_CONTAINER_CREDENTIALS_FULL_URI",
		"AWS_CONTAINER_AUTHORIZATION_TOKEN", "AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE",
		"AWS_CONFIG_FILE", "AWS_SHARED_CREDENTIALS_FILE", "AWS_EC2_METADATA_DISABLED", "AWS_SOMETHING_NEW", "KUBECONFIG",
	} {
		t.Setenv(name, "x")
	}
	t.Setenv("AWS_REGION", "us-east-1")
	t.Setenv("AWS_DEFAULT_REGION", "us-east-1")
	t.Setenv("HOPPER_ACCESS_TEST", "kept")
	env := accessEnv()
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if name == "KUBECONFIG" || strings.HasPrefix(name, "AWS_") && name != "AWS_REGION" && name != "AWS_DEFAULT_REGION" {
			t.Errorf("%s reaches the access calls", kv)
		}
	}
	for _, want := range []string{"HOPPER_ACCESS_TEST=kept", "AWS_REGION=us-east-1", "AWS_DEFAULT_REGION=us-east-1"} {
		if !slices.Contains(env, want) {
			t.Errorf("%s was dropped", want)
		}
	}
}

// TestTheShippedFilesAgree checks deploy/devbox: access.yaml checks every
// profile in aws-config and every context in kubeconfig, every profile
// assumes the owner's read role from the instance, and every call names a
// profile and context the box has.
func TestTheShippedFilesAgree(t *testing.T) {
	dir := filepath.Join("..", "..", "deploy", "devbox")
	access, err := LoadAccessConfig(filepath.Join(dir, "access.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	profiles := awsProfiles(t, filepath.Join(dir, "aws-config"))
	var names []string
	for name, settings := range profiles {
		names = append(names, name)
		if settings["credential_source"] != "Ec2InstanceMetadata" {
			t.Errorf("profile %s: credential_source %q", name, settings["credential_source"])
		}
		if !regexp.MustCompile(`^arn:aws:iam::\d{12}:role/devbox-readonly-DEVBOX_OWNER$`).MatchString(settings["role_arn"]) {
			t.Errorf("profile %s: role_arn %q", name, settings["role_arn"])
		}
		if settings["region"] == "" {
			t.Errorf("profile %s has no region", name)
		}
		if strings.Contains(name, "pci") {
			t.Errorf("profile %s: the box has no PCI access", name)
		}
	}
	slices.Sort(names)
	checked := slices.Sorted(slices.Values(access.AWSProfiles))
	if !slices.Equal(names, checked) {
		t.Errorf("aws-config has %v; access.yaml checks %v", names, checked)
	}

	data, err := os.ReadFile(filepath.Join(dir, "kubeconfig"))
	if err != nil {
		t.Fatal(err)
	}
	var kube struct {
		Clusters []struct {
			Name    string `yaml:"name"`
			Cluster struct {
				Server string `yaml:"server"`
			} `yaml:"cluster"`
		} `yaml:"clusters"`
		Users []struct {
			Name string `yaml:"name"`
			User struct {
				Exec struct {
					Command string   `yaml:"command"`
					Args    []string `yaml:"args"`
				} `yaml:"exec"`
			} `yaml:"user"`
		} `yaml:"users"`
		Contexts []struct {
			Name    string `yaml:"name"`
			Context struct {
				Cluster string `yaml:"cluster"`
				User    string `yaml:"user"`
			} `yaml:"context"`
		} `yaml:"contexts"`
		CurrentContext string `yaml:"current-context"`
	}
	if err := yaml.Unmarshal(data, &kube); err != nil {
		t.Fatal(err)
	}
	users := map[string][]string{}
	for _, u := range kube.Users {
		if u.User.Exec.Command != "aws" {
			t.Errorf("user %s runs %q", u.Name, u.User.Exec.Command)
		}
		users[u.Name] = u.User.Exec.Args
		if i := slices.Index(u.User.Exec.Args, "--profile"); i < 0 || profiles[u.User.Exec.Args[i+1]] == nil {
			t.Errorf("user %s: args %v name no profile in aws-config", u.Name, u.User.Exec.Args)
		}
	}
	clusters := map[string]string{}
	for _, c := range kube.Clusters {
		clusters[c.Name] = c.Cluster.Server
	}
	var contexts []string
	for _, c := range kube.Contexts {
		contexts = append(contexts, c.Name)
		if clusters[c.Context.Cluster] != "https://"+c.Context.Cluster+".tail3d4e4.ts.net" {
			t.Errorf("context %s: cluster %s at %q", c.Name, c.Context.Cluster, clusters[c.Context.Cluster])
		}
		if users[c.Context.User] == nil {
			t.Errorf("context %s: no user %s", c.Name, c.Context.User)
		}
	}
	if !slices.Contains(contexts, kube.CurrentContext) {
		t.Errorf("current-context %q is not a context", kube.CurrentContext)
	}
	if !slices.Equal(slices.Sorted(slices.Values(contexts)), slices.Sorted(slices.Values(access.KubeContexts))) {
		t.Errorf("kubeconfig has %v; access.yaml checks %v", contexts, access.KubeContexts)
	}

	for _, p := range slices.Concat(access.Reads, access.MustFail) {
		for i, arg := range p.Command[:len(p.Command)-1] {
			next := p.Command[i+1]
			if arg == "--profile" && profiles[next] == nil {
				t.Errorf("%s: no profile %s", p.Name, next)
			}
			if arg == "--context" && !slices.Contains(contexts, next) {
				t.Errorf("%s: no context %s", p.Name, next)
			}
		}
	}
}

// awsProfiles reads an AWS config file's [profile ...] sections.
func awsProfiles(t *testing.T, path string) map[string]map[string]string {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	profiles := map[string]map[string]string{}
	var current map[string]string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		switch {
		case line == "" || strings.HasPrefix(line, "#"):
		case strings.HasPrefix(line, "[profile ") && strings.HasSuffix(line, "]"):
			current = map[string]string{}
			profiles[strings.TrimSuffix(strings.TrimPrefix(line, "[profile "), "]")] = current
		case strings.HasPrefix(line, "["):
			current = nil
		case current != nil:
			k, v, _ := strings.Cut(line, "=")
			current[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatal(err)
	}
	return profiles
}
