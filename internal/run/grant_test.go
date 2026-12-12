package run

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

func kubectlGrant() Grant {
	return Grant{
		Scope:    Scope{Site: SiteBastion, Tool: ToolKubectl, Context: "eks-staging", Namespace: "api", Verbs: []string{"rollout", "scale"}, Kinds: []string{"deployment"}},
		Duration: "30m",
		Reason:   "Blue-green switch of api in staging",
	}
}

func awsGrant() Grant {
	return Grant{
		Scope:    Scope{Site: SiteBastion, Tool: ToolAWS, Account: "123456789012", Verbs: []string{"eks:update-nodegroup-*", "autoscaling:set-desired-capacity"}},
		Duration: "2h",
		MaxRuns:  10,
		Reason:   "Roll the staging nodegroups",
	}
}

func TestGrantLimitsNameTheRule(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Grant)
		want   string
	}{
		{"kubectl grant", func(*Grant) {}, ""},
		{"wildcard namespace", func(g *Grant) { g.Scope.Namespace = "*" }, ""},
		{"subcommand verb", func(g *Grant) { g.Scope.Verbs = []string{"rollout restart"} }, ""},
		{"kinds", func(g *Grant) { g.Scope.Kinds = []string{"deployment", "deploy"} }, ""},
		{"laptop", func(g *Grant) { g.Scope.Site = SiteLaptop }, ""},
		{"four hours", func(g *Grant) { g.Duration = "4h" }, ""},
		{"one minute", func(g *Grant) { g.Duration = "1m" }, ""},
		{"a read beside a write", func(g *Grant) { g.Scope.Verbs = []string{"rollout restart", "rollout status"} }, ""},
		{"pci", func(g *Grant) { g.Scope.Site = SitePCI }, "a grant for site pci is refused"},
		{"proxy", func(g *Grant) { g.Scope.Site = SiteProxy }, "http steps are never granted"},
		{"no site", func(g *Grant) { g.Scope.Site = "" }, "scope.site is required"},
		{"unknown site", func(g *Grant) { g.Scope.Site = "moon" }, `scope.site "moon" does not exist`},
		{"script", func(g *Grant) { g.Scope.Tool = "script" }, "tool script is never granted"},
		{"http", func(g *Grant) { g.Scope.Tool = "http" }, "tool http is never granted"},
		{"terraform", func(g *Grant) { g.Scope.Tool = "terraform" }, "Ben approves every plan and apply"},
		{"merges", func(g *Grant) { g.Scope.Tool = "gh" }, "merges are Ben's"},
		{"helm", func(g *Grant) { g.Scope.Tool = "helm" }, `scope.tool "helm" cannot be granted`},
		{"no tool", func(g *Grant) { g.Scope.Tool = "" }, "scope.tool is required"},
		{"no context", func(g *Grant) { g.Scope.Context = "" }, "scope.context is required"},
		{"bad context", func(g *Grant) { g.Scope.Context = "a b" }, `scope.context "a b" is not a kube context name`},
		{"no namespace", func(g *Grant) { g.Scope.Namespace = "" }, "scope.namespace is required"},
		{"namespace pattern", func(g *Grant) { g.Scope.Namespace = "api-*" }, `scope.namespace "api-*" is not a namespace name`},
		{"account on kubectl", func(g *Grant) { g.Scope.Account = "123456789012" }, "scope.account does not apply to kubectl"},
		{"no verbs", func(g *Grant) { g.Scope.Verbs = nil }, "scope.verbs needs at least 1 verb"},
		{"eleven verbs", func(g *Grant) {
			g.Scope.Verbs = strings.Fields("scale scale scale scale scale scale scale scale scale scale scale")
		}, "11 verbs; the limit is 10"},
		{"unknown verb", func(g *Grant) { g.Scope.Verbs = []string{"frobnicate"} }, "not a kubectl command hopper runs"},
		{"config", func(g *Grant) { g.Scope.Verbs = []string{"config"} }, "not a kubectl command hopper runs"},
		{"exec", func(g *Grant) { g.Scope.Verbs = []string{"exec"} }, "kubectl exec is never granted"},
		{"cp", func(g *Grant) { g.Scope.Verbs = []string{"cp"} }, "kubectl cp is never granted"},
		{"subcommand of a plain verb", func(g *Grant) { g.Scope.Verbs = []string{"scale deployment"} }, "a command and its subcommand"},
		{"three words", func(g *Grant) { g.Scope.Verbs = []string{"rollout restart now"} }, "a command and its subcommand"},
		{"only reads", func(g *Grant) { g.Scope.Verbs = []string{"rollout history", "rollout status"} }, "there are no read grants"},
		{"bad kind", func(g *Grant) { g.Scope.Kinds = []string{"Deployment"} }, `kind 1 "Deployment": not a lower-case resource kind`},
		{"no kinds", func(g *Grant) { g.Scope.Kinds = nil }, "scope.kinds is required for kubectl"},
		{"a verb whose flags hopper does not read", func(g *Grant) { g.Scope.Verbs = []string{"apply"} }, `verb 1 "apply": not a verb a grant covers`},
		{"get", func(g *Grant) { g.Scope.Verbs = []string{"get", "scale"} }, `verb 1 "get": not a verb a grant covers`},
		{"a cluster-wide kind in a namespace", func(g *Grant) { g.Scope.Kinds = []string{"node"} }, `kind 1 "node": it is cluster-wide`},
		{"an unknown kind in a namespace", func(g *Grant) { g.Scope.Kinds = []string{"widgets"} }, "hopper cannot tell whether it lives in a namespace"},
		{"a cluster-wide kind anywhere", func(g *Grant) { g.Scope.Namespace, g.Scope.Kinds = "*", []string{"node", "widgets"} }, ""},
		{"eleven kinds", func(g *Grant) { g.Scope.Kinds = strings.Fields("a b c d e f g h i j k") }, "11 kinds; the limit is 10"},
		{"no duration", func(g *Grant) { g.Duration = "" }, "duration is required"},
		{"bad duration", func(g *Grant) { g.Duration = "half an hour" }, `duration "half an hour" is not a duration`},
		{"over four hours", func(g *Grant) { g.Duration = "4h1m" }, "duration is 4h1m0s; it must be 1m0s to 4 hours"},
		{"part of a minute", func(g *Grant) { g.Duration = "90s" }, "duration is 1m30s; it must be whole minutes"},
		{"under a minute", func(g *Grant) { g.Duration = "30s" }, "it must be 1m0s to 4 hours"},
		{"cap over 100", func(g *Grant) { g.MaxRuns = 101 }, "max_runs is 101; it must be 1 to 100"},
		{"negative cap", func(g *Grant) { g.MaxRuns = -1 }, "max_runs is -1"},
		{"no reason", func(g *Grant) { g.Reason = " " }, "reason is required"},
		{"long reason", func(g *Grant) { g.Reason = strings.Repeat("x", 301) }, "reason is 301 characters; the limit is 300"},
		{"escape in reason", func(g *Grant) { g.Reason = "ok\x1b[2J" }, "reason contains a control character"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := kubectlGrant()
			tt.change(&g)
			checkGrantErr(t, g.Validate(), tt.want)
		})
	}
}

func TestAWSGrantLimits(t *testing.T) {
	tests := []struct {
		name   string
		change func(*Grant)
		want   string
	}{
		{"aws grant", func(*Grant) {}, ""},
		{"whole service", func(g *Grant) { g.Scope.Verbs = []string{"ecs:*"} }, ""},
		{"a service with no covered operation", func(g *Grant) { g.Scope.Verbs = []string{"ec2:*"} }, `verb 1 "ec2:*" covers no operation a grant can cover`},
		{"lambda invoke", func(g *Grant) { g.Scope.Verbs = []string{"lambda:invoke"} }, "covers no operation a grant can cover"},
		{"no account", func(g *Grant) { g.Scope.Account = "" }, "scope.account must be a 12-digit AWS account ID"},
		{"profile, not account", func(g *Grant) { g.Scope.Account = "staging" }, `not "staging"`},
		{"context on aws", func(g *Grant) { g.Scope.Context = "eks-staging" }, "scope.context does not apply to aws"},
		{"namespace on aws", func(g *Grant) { g.Scope.Namespace = "api" }, "scope.namespace does not apply to aws"},
		{"kinds on aws", func(g *Grant) { g.Scope.Kinds = []string{"pod"} }, "scope.kinds and scope.selectors do not apply to aws"},
		{"selectors on aws", func(g *Grant) { g.Scope.Selectors = true }, "scope.kinds and scope.selectors do not apply to aws"},
		{"no colon", func(g *Grant) { g.Scope.Verbs = []string{"eks update-nodegroup-version"} }, "is not service:operation"},
		{"star in the middle", func(g *Grant) { g.Scope.Verbs = []string{"eks:update-*-version"} }, "is not service:operation"},
		{"star service", func(g *Grant) { g.Scope.Verbs = []string{"*:*"} }, "is not service:operation"},
		{"upper case", func(g *Grant) { g.Scope.Verbs = []string{"EKS:UpdateNodegroupVersion"} }, "is not service:operation"},
		{"configure", func(g *Grant) { g.Scope.Verbs = []string{"configure:set"} }, "aws configure is never granted"},
		{"ssm get-parameter", func(g *Grant) { g.Scope.Verbs = []string{"ssm:get-parameter"} }, "covers no operation a grant can cover"},
		{"ssm", func(g *Grant) { g.Scope.Verbs = []string{"ssm:*"} }, "covers no operation a grant can cover"},
		{"a wildcard over writes", func(g *Grant) { g.Scope.Verbs = []string{"autoscaling:*"} }, ""},
		{"s3", func(g *Grant) { g.Scope.Verbs = []string{"s3:cp"} }, "covers no operation a grant can cover"},
		{"s3api", func(g *Grant) { g.Scope.Verbs = []string{"s3api:put-object"} }, "covers no operation a grant can cover"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := awsGrant()
			tt.change(&g)
			checkGrantErr(t, g.Validate(), tt.want)
		})
	}
}

func TestParseGrant(t *testing.T) {
	g, err := ParseGrant([]byte(`
reason: Blue-green switch of api in staging
duration: 30m
max_runs: 20
scope:
  site: bastion
  tool: kubectl
  context: eks-staging
  namespace: api
  verbs: [rollout, scale]
  kinds: [deployment]
`))
	if err != nil {
		t.Fatal(err)
	}
	if err := g.Validate(); err != nil {
		t.Fatal(err)
	}
	if g.Runs() != 20 || g.Scope.Kinds[0] != "deployment" {
		t.Errorf("parsed %+v", g)
	}
	for name, data := range map[string]string{
		"unknown field": "reason: r\nduration: 30m\nscope: {site: bastion}\nwhen: now\n",
		"two documents": "reason: r\n---\nreason: s\n",
		"empty":         "",
		"cut reason":    "reason: roll api # then scale\nduration: 30m\n",
	} {
		if _, err := ParseGrant([]byte(data)); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%s: got %v, want an invalid-input error", name, err)
		}
	}
}

func TestGrantRunsDefaultsTo50(t *testing.T) {
	g := kubectlGrant()
	if g.Runs() != DefaultGrantRuns || DefaultGrantRuns != 50 {
		t.Errorf("runs = %d", g.Runs())
	}
}

func TestScopeWords(t *testing.T) {
	k := kubectlGrant().Scope
	if got, want := k.Words(), "kubectl rollout or scale on deployment by name in namespace api of context eks-staging, on the bastion"; got != want {
		t.Errorf("kubectl: %q, want %q", got, want)
	}
	k.Namespace, k.Kinds, k.Site, k.Selectors = "*", []string{"deployment", "statefulset"}, SiteLaptop, true
	want := "kubectl rollout or scale on deployment or statefulset by name, label selector or --all in any namespace of context eks-staging, on the laptop"
	if got := k.Words(); got != want {
		t.Errorf("kubectl wildcard: %q, want %q", got, want)
	}
	a := awsGrant().Scope
	if got, want := a.Words(), "aws eks:update-nodegroup-* or autoscaling:set-desired-capacity in account 123456789012, on the bastion"; got != want {
		t.Errorf("aws: %q, want %q", got, want)
	}
}

func checkGrantErr(t *testing.T, err error, want string) {
	t.Helper()
	if want == "" {
		if err != nil {
			t.Errorf("got %v, want no error", err)
		}
		return
	}
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), want) {
		t.Errorf("got %v, want an invalid-input error containing %q", err, want)
	}
}
