package approve

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
)

var (
	kubeScope = run.Scope{
		Site: run.SiteBastion, Tool: run.ToolKubectl, Context: "eks-staging", Namespace: "api",
		Verbs: []string{"rollout", "scale"}, Kinds: []string{"deployment"},
	}
	awsScope = run.Scope{
		Site: run.SiteBastion, Tool: run.ToolAWS, Account: "123456789012",
		Verbs: []string{"eks:update-nodegroup-*", "autoscaling:set-desired-capacity"},
	}
)

// composed builds a step the way the laptop sees it: composed from the
// agent's fields by the run package, then resolved.
func composed(
	t *testing.T,
	on run.Site,
	tool run.Tool,
	target run.Target,
	account string,
	args ...string,
) GrantStep {
	t.Helper()
	r := run.Request{Site: on, Summary: "r", Steps: []run.Step{{Tool: tool, Target: target, Args: args}}}
	commands, err := r.Compose()
	if err != nil {
		t.Fatalf("compose %v: %v", args, err)
	}
	resolved := run.Resolved{AccountID: account, Region: target.Region}
	if tool == run.ToolKubectl {
		resolved = run.Resolved{Context: target.Context, Namespace: target.Namespace}
	}
	return GrantStep{Site: on, Command: commands[0], Resolved: resolved}
}

func kube(t *testing.T, on run.Site, context, namespace string, args ...string) GrantStep {
	t.Helper()
	return composed(t, on, run.ToolKubectl, run.Target{Context: context, Namespace: namespace}, "", args...)
}

func aws(t *testing.T, on run.Site, account string, args ...string) GrantStep {
	t.Helper()
	return composed(t, on, run.ToolAWS, run.Target{Profile: "staging", Region: "us-west-2"}, account, args...)
}

func with(s run.Scope, change func(*run.Scope)) run.Scope {
	s.Verbs, s.Kinds = slices.Clone(s.Verbs), slices.Clone(s.Kinds)
	change(&s)
	return s
}

func TestMatch(t *testing.T) {
	bastion, laptop, pci := run.SiteBastion, run.SiteLaptop, run.SitePCI
	anyNamespace := with(kubeScope, func(s *run.Scope) { s.Namespace = "*" })
	deployments := with(kubeScope, func(s *run.Scope) { s.Kinds = []string{"deployment"} })
	restartOnly := with(kubeScope, func(s *run.Scope) { s.Verbs = []string{"rollout restart"} })
	setGroup := with(kubeScope, func(s *run.Scope) { s.Verbs = []string{"set", "annotate"} })
	wholeECS := with(awsScope, func(s *run.Scope) { s.Verbs = []string{"ecs:*"} })
	purges := with(awsScope, func(s *run.Scope) { s.Verbs = []string{"sqs:purge-queue"} })
	lambdaGrant := with(awsScope, func(s *run.Scope) { s.Verbs = []string{"lambda:invoke"} })
	onLaptop := with(kubeScope, func(s *run.Scope) { s.Site = laptop })
	pciGrant := with(kubeScope, func(s *run.Scope) { s.Site = pci })
	scriptGrant := with(kubeScope, func(s *run.Scope) { s.Tool = "script" })
	deletes := with(kubeScope, func(s *run.Scope) {
		s.Verbs, s.Kinds = []string{"delete", "label", "patch", "set"}, []string{"deployment", "pod"}
	})
	noKinds := with(kubeScope, func(s *run.Scope) { s.Kinds = nil })
	bySelector := with(kubeScope, func(s *run.Scope) { s.Selectors = true })
	deletesBySelector := with(deletes, func(s *run.Scope) { s.Selectors = true })
	deletesAnywhere := with(deletes, func(s *run.Scope) { s.Namespace = "*" })
	drainNodes := with(kubeScope, func(s *run.Scope) { s.Namespace, s.Verbs, s.Kinds = "*", []string{"drain", "cordon"}, []string{"node"} })
	drainAnything := with(drainNodes, func(s *run.Scope) { s.Kinds = nil })
	eksUpdates := with(awsScope, func(s *run.Scope) { s.Verbs = []string{"eks:update-*"} })
	s3Grant := with(awsScope, func(s *run.Scope) { s.Verbs = []string{"s3api:put-object"} })

	tests := []struct {
		name  string
		scope run.Scope
		step  func(t *testing.T) GrantStep
		want  bool
		why   string
	}{
		// The scope's verbs.
		{"rollout restart", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy/api")
		}, true, ""},
		{"rollout status after it", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "status", "deploy/api", "--timeout", "5m")
		}, true, ""},
		{"rollout undo", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "undo", "deploy/api")
		}, true, ""},
		{"scale", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api-green", "--replicas", "3")
		}, true, ""},
		{"delete", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "deploy/api-blue")
		}, false, "kubectl delete is not one of the granted verbs"},
		{"delete naming rollout later", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "deploy", "rollout")
		}, false, "kubectl delete is not one of the granted verbs"},
		{"patch", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "patch", "deploy/api", "--type", "merge", "-p", "{}")
		}, false, "kubectl patch"},
		{"drain", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "drain", "ip-10-0-0-1")
		}, false, "kubectl drain"},
		{"restart-only grant, restart", restartOnly, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy/api")
		}, true, ""},
		{"restart-only grant, undo", restartOnly, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "undo", "deploy/api")
		}, false, "kubectl rollout undo is not one of the granted verbs"},
		{"restart-only grant, bare rollout", restartOnly, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "--help")
		}, false, `kubectl "rollout --help" is not a verb a grant covers`},
		{"set covers set image", setGroup, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "set", "image", "deploy/api", "api=x:2")
		}, true, ""},
		{"a verb is a whole word", setGroup, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "1")
		}, false, "kubectl scale"},
		{"an escape sequence in the subcommand", restartOnly, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "re\x1b[2Jstart", "deploy/api")
		}, false, "is not a verb a grant covers"},

		// The namespace.
		{"another namespace", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "web", "rollout", "restart", "deploy/api")
		}, false, "the step's namespace is web, not api"},
		{"the context's default namespace", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "rollout", "restart", "deploy/api")
		}, false, "the step's namespace is the context's default, not api"},
		{"all namespaces", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "rollout", "restart", "deploy", "-A")
		}, false, "the step's namespace is all namespaces, not api"},
		{"a namespace that starts the same", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api-2", "scale", "deploy/api", "--replicas", "1")
		}, false, "not api"},
		{"wildcard namespace, another namespace", anyNamespace, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "web", "rollout", "restart", "deploy/api")
		}, true, ""},
		{"wildcard namespace, the default", anyNamespace, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "scale", "deploy/api", "--replicas", "1")
		}, true, ""},
		{"wildcard namespace, all namespaces", anyNamespace, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "rollout", "restart", "deploy", "-A")
		}, false, "-A is not a flag hopper knows"},
		{"wildcard namespace, another context", anyNamespace, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-prod", "api", "rollout", "restart", "deploy/api")
		}, false, `the step uses context "eks-prod", not eks-staging`},

		// The context, site and tool.
		{"another context", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-prod", "api", "rollout", "restart", "deploy/api")
		}, false, `context "eks-prod"`},
		{"a context that starts the same", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging-2", "api", "rollout", "restart", "deploy/api")
		}, false, `context "eks-staging-2"`},
		{"a context that did not resolve", kubeScope, func(t *testing.T) GrantStep {
			st := kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy/api")
			st.Resolved.Context = ""
			return st
		}, false, `context ""`},
		{"the laptop under a bastion grant", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, laptop, "eks-staging", "api", "rollout", "restart", "deploy/api")
		}, false, "the step runs on laptop, not bastion"},
		{"a laptop grant on the laptop", onLaptop, func(t *testing.T) GrantStep {
			return kube(t, laptop, "eks-staging", "api", "rollout", "restart", "deploy/api")
		}, true, ""},
		{"a pci step", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, pci, "eks-staging", "api", "rollout", "restart", "deploy/api")
		}, false, "PCI steps are never granted"},
		{"a pci grant", pciGrant, func(t *testing.T) GrantStep {
			return kube(t, pci, "eks-staging", "api", "rollout", "restart", "deploy/api")
		}, false, "the grant is not valid"},
		{"an aws step under a kubectl grant", kubeScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "eks", "update-nodegroup-version")
		}, false, "the step is aws, not kubectl"},
		{"a script grant", scriptGrant, func(t *testing.T) GrantStep {
			return GrantStep{Site: bastion, Command: run.Command{Tool: "script", Argv: []string{"bash", "roll.sh"}}}
		}, false, "the grant is not valid"},
		{"a script step", kubeScope, func(*testing.T) GrantStep {
			return GrantStep{Site: bastion, Command: run.Command{Tool: "script", Argv: []string{"bash", "roll.sh"}, Action: run.Action{Verb: "rollout"}}}
		}, false, "the step is script, not kubectl"},
		{"an http step", kubeScope, func(*testing.T) GrantStep {
			return GrantStep{Site: run.SiteProxy, Command: run.Command{Tool: "http"}}
		}, false, "the step runs on proxy"},

		// Resource kinds.
		{"a kind by its short name", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy/api")
		}, true, ""},
		{"a kind by its plural", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deployments", "api", "--replicas", "2")
		}, true, ""},
		{"a kind with its group", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deployment.apps/api")
		}, true, ""},
		{"a kind in capitals", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "Deployment/api")
		}, true, ""},
		{"another kind", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "sts/kafka", "--replicas", "3")
		}, false, "kind statefulset is not one of the granted kinds"},
		{"two kinds, one granted", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy/api,sts/kafka")
		}, false, "is not a resource name"},
		{"a kind after a flag", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "--replicas", "2", "deployment/api")
		}, true, ""},
		{"a kind hidden by an escape", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy\x1b[8m/api")
		}, false, "is not a resource kind"},
		{"a grant with no kinds", noKinds, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "sts/kafka", "--replicas", "3")
		}, false, "scope.kinds is required for kubectl"},
		{"a rolebinding under a restart grant", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "patch", "rolebinding/api", "--type", "merge", "-p", `{"subjects":[]}`)
		}, false, "kind rolebinding is not one of the granted kinds"},
		{"a secret", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "secret/api-db")
		}, false, "kind secret is not one of the granted kinds"},

		// Every resource the step names, read strictly (Codex P1s).
		{"a second resource of another kind", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "sts/database", "--replicas=0")
		}, false, "kind statefulset is not one of the granted kinds"},
		{"a comma list of kinds", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy,sts", "api", "--replicas", "0")
		}, false, "kind statefulset"},
		{"TYPE NAME mixed with TYPE/NAME", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy", "api", "sts/database", "--replicas", "0")
		}, false, "every one must be"},
		{"a resource after --", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "--", "node/worker")
		}, false, "kind node is cluster-wide"},
		{"a value flag swallows what kubectl would", deployments, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "--replicas", "deploy/api", "sts/database")
		}, false, "kind statefulset"},
		{"a cluster-wide kind under a namespace grant", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "node/worker")
		}, false, "kind node is cluster-wide"},
		{"a namespace object under a namespace grant", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "ns", "web")
		}, false, "kind namespace is cluster-wide"},
		{"a cluster role", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "clusterrolebinding/admin")
		}, false, "cluster-wide"},
		{"an unknown kind", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "widgets.example.com/w")
		}, false, "kind widgets.example.com may not live in a namespace"},
		{"a cluster-wide kind under a wildcard grant that does not name it", deletesAnywhere, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "delete", "node/worker")
		}, false, "kind node is cluster-wide"},
		{"drain under a wildcard grant that names node", drainNodes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "drain", "ip-10-0-0-1.ec2.internal", "--ignore-daemonsets", "--delete-emptydir-data")
		}, true, ""},
		{"drain under a wildcard grant with no kinds", drainAnything, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "cordon", "ip-10-0-0-1")
		}, false, "scope.kinds is required for kubectl"},
		{"cordon of every node", drainNodes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "cordon", "-l", "pool=old")
		}, false, "the step picks node objects by label selector or --all"},
		{"a namespaced delete", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pod", "api-0", "api-1", "--wait=false")
		}, true, ""},
		{"a label", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "label", "deploy/api", "tier=web", "old-")
		}, true, ""},
		{"a label on a node", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "label", "node/worker", "tier=web")
		}, false, "kind node is cluster-wide"},
		{"a cluster role hidden among labels", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "label", "deploy/api", "clusterrole/system:x", "tier=web")
		}, false, "is not a resource name"},
		{"a patch", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "patch", "deploy/api", "--type", "merge", "-p", `{"spec":{}}`)
		}, true, ""},

		// Flags that reach past the arguments, or that hopper does not know.
		{"--raw", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "--raw=/api/v1/namespaces/other/pods/x")
		}, false, "--raw is not a flag hopper knows"},
		{"-f", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "-f", "manifest.yaml")
		}, false, "-f is not a flag hopper knows"},
		{"--filename", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "--filename=manifest.yaml")
		}, false, "--filename is not a flag"},
		{"-k", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "-k", "overlays/staging")
		}, false, "-k is not a flag"},
		{"--kustomize", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "--kustomize", "overlays/staging")
		}, false, "--kustomize is not a flag"},
		{"-A on a write under a wildcard grant", deletesAnywhere, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "delete", "pods", "--all", "-A")
		}, false, "-A is not a flag"},
		{"--all-namespaces on a write", deletesAnywhere, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "", "delete", "pods", "--all", "--all-namespaces")
		}, false, "--all-namespaces is not a flag"},
		{"set env --from", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "set", "env", "deploy/api", "--from=secret/other")
		}, false, "--from is not a flag"},
		{"patch --patch-file", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "patch", "deploy/api", "--patch-file", "p.json")
		}, false, "--patch-file is not a flag"},
		{"an unknown flag", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "1", "--frobnicate")
		}, false, "--frobnicate is not a flag"},
		{"short flags run together", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy", "-lapp=api", "--replicas", "1")
		}, false, "give each short flag on its own"},
		{"a bool flag given a word", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pod/api-0", "--force=node/x")
		}, false, "--force takes true or false"},
		{"-o go-template-file", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "1", "-o", "go-template-file=/Users/ben/.aws/credentials")
		}, false, "a grant covers only -o name, json, yaml or wide"},
		{"--output=jsonpath-file", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy/api", "--output=jsonpath-file=/etc/hosts")
		}, false, "a grant covers only -o"},
		{"--template", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "1", "--template", "/etc/hosts")
		}, false, "--template is not a flag"},
		{"--show-managed-fields", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "1", "--show-managed-fields")
		}, false, "--show-managed-fields is not a flag"},
		{"-o name", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "1", "-o", "name")
		}, true, ""},
		{"a selector", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy", "-l", "app=api")
		}, false, "the step picks deployment objects by label selector or --all, and the grant covers only objects by name"},
		{"a kind alone", kubeScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy")
		}, false, "by label selector or --all"},
		{"--all", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pods", "--all")
		}, false, "the step picks pod objects by label selector or --all"},
		{"names and a selector", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pods", "api-0", "-l", "app=api")
		}, false, "the step also picks objects by a selector or --all"},
		{"names and --selector=", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pod/api-0", "--selector=app=api")
		}, false, "the step also picks objects by a selector or --all"},
		{"names and --all", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pods", "api-0", "--all")
		}, false, "the step also picks objects by a selector or --all"},
		{"names and a field selector", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pods", "api-0", "--field-selector", "status.phase=Failed")
		}, false, "the step also picks objects by a selector or --all"},
		{"names and --all=false", deletes, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pods", "api-0", "--all=false")
		}, true, ""},
		{"names and a selector the grant opts into", deletesBySelector, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pods", "api-0", "-l", "app=api")
		}, true, ""},
		{"a selector the grant opts into", bySelector, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "rollout", "restart", "deploy", "-l", "app=api")
		}, true, ""},
		{"--all the grant opts into", deletesBySelector, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "delete", "pods", "--all")
		}, true, ""},
		{"a verb no grant covers", with(kubeScope, func(s *run.Scope) { s.Verbs = []string{"rollout"} }), func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "apply", "-f", "x.yaml")
		}, false, "is not a verb a grant covers"},
		{"argv that is not hopper's prefix", kubeScope, func(*testing.T) GrantStep {
			return GrantStep{Site: bastion, Resolved: run.Resolved{Context: "eks-staging"}, Command: run.Command{
				Tool: run.ToolKubectl, Namespace: "api",
				Argv: []string{"kubectl", "--context", "eks-staging", "-n", "web", "scale", "deploy/api", "--replicas", "1"},
			}}
		}, false, "cannot read the step's arguments apart from its target"},

		// aws service and operation patterns.
		{"aws operation under a trailing star", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "eks", "update-nodegroup-version", "--cluster-name", "staging")
		}, true, ""},
		{"another operation under the star, not on the list", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "eks", "update-nodegroup-config", "--cluster-name", "staging")
		}, false, "aws eks update-nodegroup-config is not an operation a grant covers"},
		{"an exact operation", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "autoscaling", "set-desired-capacity", "--desired-capacity", "3")
		}, true, ""},
		{"an operation the star does not cover", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "eks", "update-cluster-version")
		}, false, "eks:update-cluster-version is not one of the granted verbs"},
		{"the prefix without its dash", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "eks", "update-nodegroup")
		}, false, "eks:update-nodegroup is not"},
		{"an exact operation is not a prefix", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "autoscaling", "set-desired-capacity-now")
		}, false, "is not one of the granted verbs"},
		{"the same operation in another service", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "eksx", "update-nodegroup-version")
		}, false, "eksx:update-nodegroup-version"},
		{"terminate", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ec2", "terminate-instances", "--instance-ids", "i-1")
		}, false, "ec2:terminate-instances"},
		{"another account", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "210987654321", "eks", "update-nodegroup-version")
		}, false, `account "210987654321", not 123456789012`},
		{"an account that did not resolve", awsScope, func(t *testing.T) GrantStep {
			return aws(t, bastion, "", "eks", "update-nodegroup-version")
		}, false, `account ""`},
		{"a whole service", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--cluster", "staging", "--service", "api", "--force-new-deployment")
		}, true, ""},
		{"a whole service, an operation not on the list", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "delete-cluster", "--cluster", "staging")
		}, false, "aws ecs delete-cluster is not an operation a grant covers"},
		{"a whole service, another service", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ec2-instance-connect", "send-ssh-public-key")
		}, false, "ec2-instance-connect:send-ssh-public-key"},
		{"aws on pci", awsScope, func(t *testing.T) GrantStep {
			return aws(t, pci, "123456789012", "eks", "update-nodegroup-version")
		}, false, "PCI steps are never granted"},
		{"an ARN in the granted account", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--cluster", "arn:aws:ecs:us-west-2:123456789012:cluster/staging",
				"--service", "api", "--force-new-deployment")
		}, true, ""},
		{"an ARN in another account", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--cluster", "arn:aws:ecs:us-west-2:210987654321:cluster/staging",
				"--service", "api", "--force-new-deployment")
		}, false, "names account 210987654321, not 123456789012"},
		{"another account's queue", purges, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "sqs", "purge-queue", "--queue-url", "https://sqs.us-west-2.amazonaws.com/210987654321/jobs")
		}, false, "names account 210987654321"},
		{"an ARN with no account", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--cluster", "arn:aws:ecs:us-west-2::cluster/x", "--service", "api")
		}, false, "is not a plain value"},
		{"unicode-escaped digits in JSON", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--cluster",
				`{"c":"arn:aws:ecs:us-west-2:210987654321:cluster/x"}`, "--service", "api")
		}, false, "is not a plain value"},
		{"--cli-input-json", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--cli-input-json", `{"cluster":"x"}`)
		}, false, "--cli-input-json is not an option"},
		{"--cli-input-yaml from a file", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--cli-input-yaml", "file://params.yaml")
		}, false, "--cli-input-yaml is not an option"},
		{"--generate-cli-skeleton", wholeECS, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "ecs", "update-service", "--generate-cli-skeleton", "output")
		}, false, "--generate-cli-skeleton is not an option"},
		{"a positional argument", purges, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "sqs", "purge-queue", "/Users/ben/.zshrc")
		}, false, "takes no positional argument"},
		{"lambda invoke writing a laptop file", lambdaGrant, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "lambda", "invoke", "--function-name", "f", "/Users/ben/.zshrc")
		}, false, "the grant is not valid"},
		{"a local command under a star", eksUpdates, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "eks", "update-kubeconfig", "--name", "staging")
		}, false, "aws eks update-kubeconfig is not an operation a grant covers"},
		{"an s3 grant", s3Grant, func(t *testing.T) GrantStep {
			return aws(t, bastion, "123456789012", "s3api", "put-object", "--bucket", "b", "--key", "k")
		}, false, "the grant is not valid"},

		// Captured values are known only when the step runs.
		{"a kubectl step with a capture", kubeScope, func(*testing.T) GrantStep {
			return GrantStep{Site: bastion, Resolved: run.Resolved{Context: "eks-staging"}, Command: run.Command{
				Tool: run.ToolKubectl, Namespace: "api",
				Argv: []string{"kubectl", "--context", "eks-staging", "-n", "api", "scale", "deploy/{{name}}", "--replicas", "1"},
			}}
		}, false, "a step that uses a captured value is never granted"},
		{"an aws step with a capture", purges, func(*testing.T) GrantStep {
			return GrantStep{Site: bastion, Resolved: run.Resolved{AccountID: "123456789012"}, Command: run.Command{
				Tool: run.ToolAWS,
				Argv: []string{"aws", "--profile", "staging", "--region", "us-west-2", "sqs", "purge-queue", "--queue-url", "{{queue}}"},
			}}
		}, false, "a step that uses a captured value is never granted"},
		{"aws argv that is not hopper's prefix", awsScope, func(*testing.T) GrantStep {
			return GrantStep{Site: bastion, Resolved: run.Resolved{AccountID: "123456789012"}, Command: run.Command{
				Tool: run.ToolAWS, Argv: []string{"aws", "eks", "update-nodegroup-version", "--profile", "x"},
			}}
		}, false, "cannot read the step's arguments apart from its target"},
		{"a kubectl step under an aws grant", awsScope, func(t *testing.T) GrantStep {
			return kube(t, bastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "1")
		}, false, "the step is kubectl, not aws"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, why := Match(tt.scope, tt.step(t))
			if got != tt.want {
				t.Fatalf("match = %t (%s), want %t", got, why, tt.want)
			}
			if !strings.Contains(why, tt.why) || (tt.want && why != "") {
				t.Errorf("why = %q, want it to contain %q", why, tt.why)
			}
		})
	}
}

// The composer refuses a step that sets its own target, so the matcher
// never sees one: the namespace and context it matches are the target's.
func TestASmuggledTargetNeverReachesTheMatcher(t *testing.T) {
	for _, args := range [][]string{
		{"scale", "deploy/api", "--replicas", "1", "--namespace=web"},
		{"scale", "deploy/api", "--replicas", "1", "-n", "web"},
		{"rollout", "restart", "deploy/api", "--context", "eks-prod"},
		{"rollout", "restart", "deploy/api", "--", "-nweb"},
	} {
		r := run.Request{Site: run.SiteBastion, Summary: "r", Steps: []run.Step{
			{Tool: run.ToolKubectl, Target: run.Target{Context: "eks-staging", Namespace: "api"}, Args: args},
		}}
		if _, err := r.Compose(); err == nil {
			t.Errorf("%q composed", args)
		}
	}
	// Were one to get past the composer, the matcher refuses it too.
	for _, flag := range [][]string{
		{"--context", "eks-prod"}, {"--namespace=web"}, {"-n", "web"}, {"--kubeconfig", "/tmp/k"}, {"--server", "https://x"},
		{"--cluster", "prod"}, {"--user", "admin"}, {"--as", "admin"}, {"--as-group", "system:masters"}, {"--token", "t"},
	} {
		argv := append([]string{"kubectl", "--context", "eks-staging", "-n", "api", "scale", "deploy/api", "--replicas", "1"}, flag...)
		st := GrantStep{Site: run.SiteBastion, Resolved: run.Resolved{Context: "eks-staging"}, Command: run.Command{
			Tool: run.ToolKubectl, Namespace: "api", Argv: argv,
		}}
		if ok, why := Match(kubeScope, st); ok || !strings.Contains(why, "is not a flag hopper knows") {
			t.Errorf("%q: match = %t (%s); want refused as an unknown flag", flag, ok, why)
		}
	}
}

func TestCover(t *testing.T) {
	now := time.Date(2026, 12, 9, 20, 0, 0, 0, time.UTC)
	live := func(id string, s run.Scope) Grant {
		return Grant{ID: id, Asked: run.Grant{Scope: s}, Decision: Approved, ExpiresAt: now.Add(30 * time.Minute), MaxRuns: 3}
	}
	kubeGrant, awsGrant := live("grant-k", kubeScope), live("grant-a", awsScope)
	restart := func(t *testing.T) GrantStep {
		return kube(t, run.SiteBastion, "eks-staging", "api", "rollout", "restart", "deploy/api")
	}
	scale := func(t *testing.T) GrantStep {
		return kube(t, run.SiteBastion, "eks-staging", "api", "scale", "deploy/api", "--replicas", "2")
	}
	remove := func(t *testing.T) GrantStep {
		return kube(t, run.SiteBastion, "eks-staging", "api", "delete", "deploy/api-blue")
	}
	nodegroup := func(t *testing.T) GrantStep {
		return aws(t, run.SiteBastion, "123456789012", "eks", "update-nodegroup-version")
	}
	tests := []struct {
		name   string
		grants []Grant
		steps  []func(*testing.T) GrantStep
		want   []string
		why    string
	}{
		{"every step inside one grant", []Grant{kubeGrant}, []func(*testing.T) GrantStep{restart, scale}, []string{"grant-k", "grant-k"}, ""},
		{"one step outside asks for the whole run", []Grant{kubeGrant}, []func(*testing.T) GrantStep{restart, remove}, nil, "step 2 is outside every live grant"},
		{"the step outside comes first", []Grant{kubeGrant}, []func(*testing.T) GrantStep{remove, restart}, nil, "step 1"},
		{"steps under two grants", []Grant{kubeGrant, awsGrant}, []func(*testing.T) GrantStep{nodegroup, restart}, []string{"grant-a", "grant-k"}, ""},
		{"no grant", nil, []func(*testing.T) GrantStep{restart}, nil, "no grant is live"},
		{"expired", []Grant{func() Grant { g := kubeGrant; g.ExpiresAt = now; return g }()}, []func(*testing.T) GrantStep{restart}, nil, "no grant is live"},
		{"a second before it expires", []Grant{func() Grant { g := kubeGrant; g.ExpiresAt = now.Add(time.Second); return g }()}, []func(*testing.T) GrantStep{restart}, []string{"grant-k"}, ""},
		{"at its cap", []Grant{func() Grant { g := kubeGrant; g.Used = 3; return g }()}, []func(*testing.T) GrantStep{restart}, nil, "no grant is live"},
		{"one run left", []Grant{func() Grant { g := kubeGrant; g.Used = 2; return g }()}, []func(*testing.T) GrantStep{restart, scale}, []string{"grant-k", "grant-k"}, ""},
		{"revoked", []Grant{func() Grant { g := kubeGrant; g.RevokedAt = now.Add(-time.Minute); return g }()}, []func(*testing.T) GrantStep{restart}, nil, "no grant is live"},
		{"denied", []Grant{func() Grant { g := kubeGrant; g.Decision = Denied; return g }()}, []func(*testing.T) GrantStep{restart}, nil, "no grant is live"},
		{"a dead grant does not hide a live one", []Grant{func() Grant { g := kubeGrant; g.ID, g.Used = "grant-old", 3; return g }(), kubeGrant},
			[]func(*testing.T) GrantStep{restart}, []string{"grant-k"}, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			steps := make([]GrantStep, len(tt.steps))
			for i, f := range tt.steps {
				steps[i] = f(t)
			}
			got, why := cover(tt.grants, now, steps)
			if !slices.Equal(got, tt.want) || !strings.Contains(why, tt.why) {
				t.Errorf("cover = %q (%s), want %q (%s)", got, why, tt.want, tt.why)
			}
		})
	}
}
