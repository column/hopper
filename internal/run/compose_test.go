package run

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

var (
	staging   = Target{Profile: "staging", Region: "us-west-2"}
	eksProd   = Target{Context: "eks-prod"}
	karpenter = Target{Context: "eks-staging", Namespace: "karpenter"}
)

func composeOne(s Step) (Command, error) {
	site := SiteBastion
	if s.Tool == ToolGH || s.Tool == ToolDepot {
		site = SiteLaptop
	}
	r := Request{Site: site, Summary: "r", Steps: []Step{s}}
	cmds, err := r.Compose()
	if err != nil {
		return Command{}, err
	}
	return cmds[0], nil
}

func TestComposeBuildsTheExactArgumentList(t *testing.T) {
	tests := []struct {
		name      string
		step      Step
		want      []string
		namespace string
	}{
		{
			name: "kubectl from DESIGN.md",
			step: Step{Tool: ToolKubectl, Target: karpenter, Args: Args{"create", "pdb", "tmp-roll", "--selector", "app=api", "--max-unavailable", "1"}},
			want: []string{
				"kubectl", "--context", "eks-staging", "-n", "karpenter",
				"create", "pdb", "tmp-roll", "--selector", "app=api", "--max-unavailable", "1",
			},
			namespace: "karpenter",
		},
		{
			name: "aws from DESIGN.md",
			step: Step{Tool: ToolAWS, Target: staging, Args: Args{"eks", "update-nodegroup-version", "--cluster-name", "staging", "--nodegroup-name", "core"}},
			want: []string{
				"aws", "--profile", "staging", "--region", "us-west-2",
				"eks", "update-nodegroup-version", "--cluster-name", "staging", "--nodegroup-name", "core",
			},
		},
		{
			name: "kubectl with no namespace uses the context's default",
			step: Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"delete", "nodeclaim", "axway-pool-87flv"}},
			want: []string{"kubectl", "--context", "eks-prod", "delete", "nodeclaim", "axway-pool-87flv"},
		},
		{
			name: "shell metacharacters stay literal",
			step: Step{Tool: ToolAWS, Target: staging, Args: Args{"ec2", "create-snapshot", "--description", "it's $(rm -rf ~); `x` | y > z && \"q\""}},
			want: []string{
				"aws", "--profile", "staging", "--region", "us-west-2",
				"ec2", "create-snapshot", "--description", "it's $(rm -rf ~); `x` | y > z && \"q\"",
			},
		},
		{
			name: "non-ASCII quotes are kept as bytes",
			step: Step{Tool: ToolAWS, Target: staging, Args: Args{"ec2", "create-tags", "--tags", "Key=Name,Value=“prod” ‘db’"}},
			want: []string{
				"aws", "--profile", "staging", "--region", "us-west-2",
				"ec2", "create-tags", "--tags", "Key=Name,Value=\xe2\x80\x9cprod\xe2\x80\x9d \xe2\x80\x98db\xe2\x80\x99",
			},
		},
		{
			name: "JSON patch is one argument",
			step: Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"patch", "nodepool", "arm-pool", "--type", "merge", "-p", `{"spec":{"limits":{"cpu":"1200"}}}`}},
			want: []string{"kubectl", "--context", "eks-prod", "patch", "nodepool", "arm-pool", "--type", "merge", "-p", `{"spec":{"limits":{"cpu":"1200"}}}`},
		},
		{
			name: "an empty argument and newlines are kept",
			step: Step{Tool: ToolAWS, Target: staging, Args: Args{"ec2", "create-snapshot", "--description", "", "--x", "a\nb"}},
			want: []string{"aws", "--profile", "staging", "--region", "us-west-2", "ec2", "create-snapshot", "--description", "", "--x", "a\nb"},
		},
		{
			name:      "-- with harmless arguments after it",
			step:      Step{Tool: ToolKubectl, Target: karpenter, Args: Args{"exec", "karpenter-0", "--", "ls", "-la", "/tmp"}},
			want:      []string{"kubectl", "--context", "eks-staging", "-n", "karpenter", "exec", "karpenter-0", "--", "ls", "-la", "/tmp"},
			namespace: "karpenter",
		},
		{
			name: "flags that only start like a target flag",
			step: Step{Tool: ToolAWS, Target: staging, Args: Args{"signer", "put-signing-profile", "--profile-name", "p", "--region-name", "r", "--endpoint-type", "e"}},
			want: []string{
				"aws", "--profile", "staging", "--region", "us-west-2",
				"signer", "put-signing-profile", "--profile-name", "p", "--region-name", "r", "--endpoint-type", "e",
			},
		},
		{
			name: "kubectl flags are matched exactly",
			step: Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"api-resources", "--namespaced=true", "--context-free", "--users"}},
			want: []string{"kubectl", "--context", "eks-prod", "api-resources", "--namespaced=true", "--context-free", "--users"},
		},
		{
			name:      "-A with no target namespace is all namespaces",
			step:      Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"get", "pods", "-A"}},
			want:      []string{"kubectl", "--context", "eks-prod", "get", "pods", "-A"},
			namespace: AllNamespaces,
		},
		{
			name:      "--all-namespaces",
			step:      Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"get", "pods", "--all-namespaces"}},
			want:      []string{"kubectl", "--context", "eks-prod", "get", "pods", "--all-namespaces"},
			namespace: AllNamespaces,
		},
		{
			name:      "--all_namespaces, which kubectl reads as --all-namespaces",
			step:      Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"get", "pods", "--all_namespaces=true"}},
			want:      []string{"kubectl", "--context", "eks-prod", "get", "pods", "--all_namespaces=true"},
			namespace: AllNamespaces,
		},
		{
			name:      "-A inside combined short flags",
			step:      Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"get", "pods", "-Aw"}},
			want:      []string{"kubectl", "--context", "eks-prod", "get", "pods", "-Aw"},
			namespace: AllNamespaces,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := composeOne(tt.step)
			if err != nil {
				t.Fatalf("compose: %v", err)
			}
			if !slices.Equal(cmd.Argv, tt.want) {
				t.Errorf("argv\n got %s\nwant %s", FormatArgv(cmd.Argv), FormatArgv(tt.want))
			}
			if cmd.Namespace != tt.namespace {
				t.Errorf("namespace = %q, want %q", cmd.Namespace, tt.namespace)
			}
			if cmd.Tool != tt.step.Tool {
				t.Errorf("tool = %q, want %q", cmd.Tool, tt.step.Tool)
			}
		})
	}
}

func TestComposeDoesNotShareTheStepsArgs(t *testing.T) {
	args := Args{"get", "pods"}
	cmd, err := composeOne(Step{Tool: ToolKubectl, Target: eksProd, Args: args})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Argv[3] = "delete"
	if args[0] != "get" {
		t.Errorf("changing the command changed the step: %v", args)
	}
}

type smuggle struct {
	tool   Tool
	target Target
	args   Args
	flag   string
}

// smugglingCases spells each target flag every way the CLIs accept it:
// separate, =-joined, after --, with _ for -, abbreviated (aws) and as short
// flags alone, joined to their value and combined (kubectl).
func smugglingCases() map[string]smuggle {
	cases := map[string]smuggle{}
	awsArgs := func(extra ...string) Args { return append(Args{"eks", "update-nodegroup-version"}, extra...) }
	for _, flag := range []string{"--profile", "--region", "--endpoint-url"} {
		add := func(form string, args Args) {
			cases["aws "+flag+" "+form] = smuggle{ToolAWS, staging, args, flag}
		}
		add("separate", awsArgs(flag, "prod"))
		add("joined", awsArgs(flag+"=prod"))
		add("after --", awsArgs("--", flag, "prod"))
		add("before the operation's options", awsArgs(flag, "x", "--cluster-name", "staging"))
		add("upper case", awsArgs(strings.ToUpper(flag), "x"))
		add("underscore", awsArgs(underscored(flag), "x"))
		add("triple dash", awsArgs("-"+flag, "x"))
		add("abbreviated", awsArgs(flag[:len(flag)-2], "x"))
		add("abbreviated and joined", awsArgs(flag[:5]+"=x"))
	}
	kubectlArgs := func(extra ...string) Args { return append(Args{"get", "pods"}, extra...) }
	for _, flag := range []string{
		"--context", "--cluster", "--user", "--kubeconfig", "--namespace", "--as", "--server", "--token",
		"--as-group", "--as-uid", "--username", "--password", "--certificate-authority", "--client-certificate",
		"--client-key", "--insecure-skip-tls-verify", "--tls-server-name", "--kuberc",
	} {
		add := func(form string, target Target, args Args) {
			cases["kubectl "+flag+" "+form] = smuggle{ToolKubectl, target, args, flag}
		}
		add("separate", eksProd, kubectlArgs(flag, "prod"))
		add("joined", eksProd, kubectlArgs(flag+"=prod"))
		add("with a target namespace", karpenter, kubectlArgs(flag, "prod"))
		add("after --", eksProd, Args{"exec", "pod-0", "--", "sh", flag, "prod"})
		add("swallowing a --", eksProd, kubectlArgs("-l", "--", flag+"=prod"))
		add("underscore", eksProd, kubectlArgs(underscored(flag)+"=x"))
		add("upper case", eksProd, kubectlArgs(strings.ToUpper(flag), "x"))
		add("triple dash", eksProd, kubectlArgs("-"+flag, "x"))
	}
	for short, long := range map[string]string{"n": "--namespace", "s": "--server"} {
		add := func(form string, target Target, args Args) {
			cases["kubectl -"+short+" "+form] = smuggle{ToolKubectl, target, args, "-" + short + " (" + long + ")"}
		}
		add("separate", eksProd, kubectlArgs("-"+short, "prod"))
		add("joined", eksProd, kubectlArgs("-"+short+"prod"))
		add("with =", eksProd, kubectlArgs("-"+short+"=prod"))
		add("combined after another", eksProd, kubectlArgs("-A"+short, "prod"))
		add("combined before another", eksProd, kubectlArgs("-"+short+"w", "prod"))
		add("combined with a target namespace", karpenter, kubectlArgs("-w"+short, "prod"))
		add("after --", eksProd, Args{"exec", "pod-0", "--", "ls", "-" + short})
	}
	ghArgs := func(extra ...string) Args { return append(Args{"run", "rerun", "123"}, extra...) }
	for form, args := range map[string]Args{
		"separate":            ghArgs("--repo", "evil/repo"),
		"joined":              ghArgs("--repo=evil/repo"),
		"before the run ID":   {"run", "rerun", "--repo", "evil/repo", "123"},
		"upper case":          ghArgs("--REPO", "evil/repo"),
		"triple dash":         ghArgs("---repo", "evil/repo"),
		"after --failed":      ghArgs("--failed", "--repo", "evil/repo"),
		"after --":            ghArgs("--", "--repo", "evil/repo"),
		"short":               ghArgs("-R", "evil/repo"),
		"short joined":        ghArgs("-Revil/repo"),
		"short after another": ghArgs("-dR", "evil/repo"),
		"as the subcommand":   {"--repo", "evil/repo", "run", "rerun", "123"},
	} {
		flag := "--repo"
		if strings.Contains(form, "short") {
			flag = "-R (--repo)"
		}
		cases["gh "+flag+" "+form] = smuggle{ToolGH, Target{Repo: "column/hopper"}, args, flag}
	}
	depotArgs := func(extra ...string) Args {
		return append(Args{"ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", "k1d8btm9gw"}, extra...)
	}
	for _, flag := range []string{"--org", "--token"} {
		add := func(form string, args Args) {
			cases["depot "+flag+" "+form] = smuggle{ToolDepot, Target{Org: "zplb3wf156"}, args, flag}
		}
		add("separate", depotArgs(flag, "other"))
		add("joined", depotArgs(flag+"=other"))
		add("upper case", depotArgs(strings.ToUpper(flag), "other"))
		add("underscore", depotArgs(underscored(flag), "other"))
		add("as the workflow", Args{"ci", "retry", "kc6x4dhxrn", "--failed", "--workflow", flag + "=x"})
		add("in workflow show", Args{"ci", "workflow", "show", "k1d8btm9gw", flag, "x"})
	}
	return cases
}

func underscored(flag string) string {
	return "--" + strings.ReplaceAll(flag[2:], "-", "_")
}

func TestComposeRefusesEveryWayOfSettingTheTarget(t *testing.T) {
	for name, tt := range smugglingCases() {
		t.Run(name, func(t *testing.T) {
			_, err := composeOne(Step{Tool: tt.tool, Target: tt.target, Args: tt.args})
			if err == nil {
				t.Fatalf("composed %v; want it refused", tt.args)
			}
			if !errors.Is(err, validate.ErrInvalid) {
				t.Errorf("err = %v; want a validation error", err)
			}
			if !strings.Contains(err.Error(), "sets "+tt.flag) {
				t.Errorf("err = %q; want it to name %s", err, tt.flag)
			}
		})
	}
}

func TestComposeRefuses(t *testing.T) {
	tests := []struct {
		name string
		step Step
		site Site
		want string
	}{
		{"a tool not supported yet", Step{Tool: "helm", Target: eksProd, Args: Args{"rollback", "x"}}, SiteLaptop, `tool "helm" is not supported yet`},
		{"no tool", Step{Target: eksProd, Args: Args{"get", "pods"}}, SiteLaptop, "tool is required"},
		{"the proxy site", Step{Tool: ToolAWS, Target: staging, Args: Args{"eks", "list-clusters"}}, SiteProxy, "site proxy runs only http steps"},
		{"aws with no region", Step{Tool: ToolAWS, Target: Target{Profile: "staging"}, Args: Args{"eks", "list-clusters"}}, SiteLaptop, "target.region is required"},
		{"aws with no profile", Step{Tool: ToolAWS, Target: Target{Region: "us-west-2"}, Args: Args{"eks", "list-clusters"}}, SiteLaptop, "target.profile is required"},
		{"aws with a context", Step{Tool: ToolAWS, Target: Target{Profile: "staging", Region: "us-west-2", Context: "eks-prod"}, Args: Args{"eks", "list-clusters"}}, SiteLaptop, "target.context does not apply to aws"},
		{"kubectl with a profile", Step{Tool: ToolKubectl, Target: Target{Context: "eks-prod", Profile: "prod"}, Args: Args{"get", "pods"}}, SiteLaptop, "target.profile does not apply to kubectl"},
		{"kubectl with no context", Step{Tool: ToolKubectl, Target: Target{Namespace: "default"}, Args: Args{"get", "pods"}}, SiteLaptop, "target.context is required"},
		{"a context that is a flag", Step{Tool: ToolKubectl, Target: Target{Context: "--server=https://evil"}, Args: Args{"get", "pods"}}, SiteLaptop, `target.context "--server=https://evil" is not a kube context name`},
		{"a profile that is a flag", Step{Tool: ToolAWS, Target: Target{Profile: "--endpoint-url=x", Region: "us-west-2"}, Args: Args{"eks", "list-clusters"}}, SiteLaptop, "is not an AWS profile name"},
		{"a region with spaces", Step{Tool: ToolAWS, Target: Target{Profile: "prod", Region: "us-west-2 --profile prod"}, Args: Args{"eks", "list-clusters"}}, SiteLaptop, "is not a region"},
		{"a namespace that is not a name", Step{Tool: ToolKubectl, Target: Target{Context: "eks-prod", Namespace: "Kube System"}, Args: Args{"get", "pods"}}, SiteLaptop, "is not a namespace name"},
		{"a capture placeholder in a target", Step{Tool: ToolKubectl, Target: Target{Context: "{{ctx}}"}, Args: Args{"get", "pods"}}, SiteLaptop, "is not a kube context name"},
		{"aws options before the service", Step{Tool: ToolAWS, Target: staging, Args: Args{"--output", "text", "eks", "list-clusters"}}, SiteLaptop, "aws args start with the service and the operation"},
		{"aws with no operation", Step{Tool: ToolAWS, Target: staging, Args: Args{"eks"}}, SiteLaptop, "aws args start with the service and the operation"},
		{"aws configure", Step{Tool: ToolAWS, Target: staging, Args: Args{"configure", "set", "region", "us-east-1"}}, SiteLaptop, "aws configure is refused"},
		{"kubectl flags before the command", Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"-v", "9", "get", "pods"}}, SiteLaptop, "kubectl args start with the command"},
		{"kubectl with no args", Step{Tool: ToolKubectl, Target: eksProd}, SiteLaptop, "kubectl args start with the command"},
		{"kubectl config", Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"config", "rename-context", "eks-prod", "eks-staging"}}, SiteLaptop, "kubectl config is refused"},
		{"a kubectl plugin", Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"ns", "prod"}}, SiteLaptop, `kubectl "ns" is not a command hopper runs`},
		{"interactive kubectl edit", Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"edit", "deploy/api"}}, SiteLaptop, `kubectl "edit" is not a command hopper runs`},
		{"-A with a target namespace", Step{Tool: ToolKubectl, Target: karpenter, Args: Args{"get", "pods", "-A"}}, SiteLaptop, `-A (--all-namespaces) conflicts with target.namespace "karpenter"`},
		{"--all-namespaces with a target namespace", Step{Tool: ToolKubectl, Target: karpenter, Args: Args{"get", "pods", "--all-namespaces"}}, SiteLaptop, "conflicts with target.namespace"},
		{"a short flag with its value attached that contains n", Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"get", "pods", "-ojson"}}, SiteLaptop, `argument 3 "-ojson" sets -s (--server)`},
		{"a NUL byte", Step{Tool: ToolAWS, Target: staging, Args: Args{"eks", "list-clusters", "a\x00b"}}, SiteLaptop, "contains a NUL byte"},
		{"too many arguments", Step{Tool: ToolAWS, Target: staging, Args: append(Args{"eks", "list-clusters"}, make(Args, MaxArgs)...)}, SiteLaptop, "102 arguments; the limit is 100"},
		{"an argument that is too long", Step{Tool: ToolAWS, Target: staging, Args: Args{"eks", "list-clusters", strings.Repeat("x", ArgByteLimit+1)}}, SiteLaptop, "argument 3 is 4097 bytes; the limit is 4096"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := Request{Site: tt.site, Summary: "r", Steps: []Step{tt.step}}
			_, err := r.Compose()
			if err == nil {
				t.Fatal("composed; want it refused")
			}
			if !errors.Is(err, validate.ErrInvalid) {
				t.Errorf("err = %v; want a validation error", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q\nwant it to contain %q", err, tt.want)
			}
			if !strings.HasPrefix(err.Error(), "step 1: ") {
				t.Errorf("err = %q; want it to name the step", err)
			}
		})
	}
}

func TestFormatArgvShowsInvisibleCharacters(t *testing.T) {
	got := FormatArgv([]string{"echo", "a b", "“q”", "evil\u202egnp.exe", "tab\there", ""})
	want := `["echo", "a b", "“q”", "evil` + `\u202e` + `gnp.exe", "tab\there", ""]`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}
