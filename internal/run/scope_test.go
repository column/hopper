package run

import (
	"slices"
	"strings"
	"testing"
)

func TestParseKubectlCall(t *testing.T) {
	tests := []struct {
		name string
		args Args
		verb string
		want []Resource
		err  string
	}{
		{"TYPE/NAME", Args{"scale", "deploy/api", "--replicas", "3"}, "scale", []Resource{{"deployment", "api"}}, ""},
		{"several TYPE/NAME", Args{"scale", "deploy/api", "sts/db", "--replicas=0"}, "scale",
			[]Resource{{"deployment", "api"}, {"statefulset", "db"}}, ""},
		{"TYPE NAME NAME", Args{"delete", "pods", "api-0", "api-1"}, "delete", []Resource{{"pod", "api-0"}, {"pod", "api-1"}}, ""},
		{"a comma list of types", Args{"delete", "deploy,svc", "api"}, "delete",
			[]Resource{{"deployment", "api"}, {"service", "api"}}, ""},
		{"a type and a selector", Args{"rollout", "restart", "deploy", "-l", "app=api"}, "rollout restart",
			[]Resource{{"deployment", ""}}, ""},
		{"a value flag before the resource", Args{"scale", "--replicas", "2", "deploy/api"}, "scale", []Resource{{"deployment", "api"}}, ""},
		{"an optional flag does not take the next word", Args{"delete", "--dry-run", "pod", "x"}, "delete", []Resource{{"pod", "x"}}, ""},
		{"a short flag with =", Args{"scale", "deploy", "-l=app=api", "--replicas", "1"}, "scale", []Resource{{"deployment", ""}}, ""},
		{"label pairs", Args{"label", "deploy/api", "tier=web", "old-"}, "label", []Resource{{"deployment", "api"}}, ""},
		{"taint pairs", Args{"taint", "nodes", "ip-1", "dedicated:NoSchedule"}, "taint", []Resource{{"node", "ip-1"}}, ""},
		{"set image", Args{"set", "image", "deploy/api", "api=repo/api:2"}, "set image", []Resource{{"deployment", "api"}}, ""},
		{"drain", Args{"drain", "ip-1.ec2.internal", "--ignore-daemonsets"}, "drain", []Resource{{"node", "ip-1.ec2.internal"}}, ""},
		{"cordon by selector", Args{"cordon", "-l", "pool=a"}, "cordon", []Resource{{"node", ""}}, ""},
		{"after --", Args{"delete", "--", "node/x"}, "delete", []Resource{{"node", "x"}}, ""},
		{"an unknown kind is kept", Args{"delete", "widgets.example.com/w"}, "delete", []Resource{{"widgets.example.com", "w"}}, ""},

		{"no resource", Args{"delete", "--all"}, "", nil, "names no resource"},
		{"mixed forms", Args{"scale", "deploy", "api", "sts/db"}, "", nil, "every one must be"},
		{"a pair where a name goes", Args{"scale", "deploy", "api=x"}, "", nil, "is not a resource name"},
		{"--raw", Args{"delete", "--raw", "/api/v1/x"}, "", nil, "--raw is not a flag"},
		{"-f", Args{"scale", "-f", "x.yaml", "--replicas", "1"}, "", nil, "-f is not a flag"},
		{"-A", Args{"delete", "pods", "--all", "-A"}, "", nil, "-A is not a flag"},
		{"run-together shorts", Args{"scale", "deploy", "-lapp=x"}, "", nil, "give each short flag on its own"},
		{"a value flag at the end", Args{"scale", "deploy/api", "--replicas"}, "", nil, "--replicas needs a value"},
		{"a bool given a word", Args{"delete", "pod/x", "--now=yes"}, "", nil, "--now takes true or false"},
		{"a read", Args{"get", "pods"}, "", nil, `kubectl "get" is not a verb a grant covers`},
		{"exec", Args{"exec", "api-0", "--", "sh"}, "", nil, "not a verb a grant covers"},
		{"set selector", Args{"set", "selector", "svc/api", "app=x"}, "", nil, `"set selector" is not a verb`},
		{"a group with no subcommand", Args{"rollout"}, "", nil, "needs its subcommand"},
		{"a node name with a slash", Args{"drain", "node/x"}, "", nil, "is not a node name"},
		{"-o name", Args{"scale", "deploy/api", "--replicas", "1", "-o", "name"}, "scale", []Resource{{"deployment", "api"}}, ""},
		{"--output=json", Args{"delete", "pod/x", "--output=json"}, "delete", []Resource{{"pod", "x"}}, ""},
		{"-o=yaml", Args{"label", "deploy/api", "a=b", "-o=yaml"}, "label", []Resource{{"deployment", "api"}}, ""},
		{"a template file", Args{"scale", "deploy/api", "--replicas", "1", "-o", "go-template-file=/Users/ben/.aws/credentials"}, "", nil,
			"a grant covers only -o name, json, yaml or wide"},
		{"a jsonpath file", Args{"delete", "pod/x", "--output=jsonpath-file=/etc/hosts"}, "", nil, "a grant covers only -o"},
		{"an inline template", Args{"rollout", "status", "deploy/api", "-o", "go-template={{.status}}"}, "", nil, "a grant covers only -o"},
		{"jsonpath", Args{"patch", "deploy/api", "-p", "{}", "-o", "jsonpath={.spec}"}, "", nil, "a grant covers only -o"},
		{"custom columns file", Args{"label", "deploy/api", "a=b", "-o=custom-columns-file=/tmp/c"}, "", nil, "a grant covers only -o"},
		{"--template", Args{"scale", "deploy/api", "--replicas", "1", "-o", "go-template", "--template", "/x"}, "", nil, "a grant covers only -o"},
		{"--template alone", Args{"scale", "deploy/api", "--replicas", "1", "--template=/x"}, "", nil, "--template is not a flag"},
		{"--show-managed-fields", Args{"scale", "deploy/api", "--replicas", "1", "--show-managed-fields"}, "", nil,
			"--show-managed-fields is not a flag"},
		{"a colon is a resource to label", Args{"label", "deploy/api", "clusterrole/system:x", "a=b"}, "", nil, `"system:x" is not a resource name`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseKubectlCall(tt.args)
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) {
					t.Fatalf("got %+v, %v; want an error containing %q", got, err, tt.err)
				}
				return
			}
			if err != nil || got.Verb != tt.verb || !slices.Equal(got.Resources, tt.want) {
				t.Fatalf("got %+v, %v; want %s %+v", got, err, tt.verb, tt.want)
			}
		})
	}
}

func TestScopeOf(t *testing.T) {
	for kind, want := range map[string]KindScope{
		"deploy": KindNamespaced, "Deployments.apps": KindNamespaced, "pods": KindNamespaced,
		"no": KindCluster, "ns": KindCluster, "pv": KindCluster, "crd": KindCluster, "clusterrolebinding": KindCluster,
		"widgets": KindUnknown, "deployment.v1.apps": KindUnknown,
	} {
		if got := ScopeOf(kind); got != want {
			t.Errorf("ScopeOf(%q) = %d, want %d", kind, got, want)
		}
	}
}

func TestCheckAWSCall(t *testing.T) {
	const account = "123456789012"
	tests := []struct {
		name string
		args Args
		err  string
	}{
		{"force a deployment", Args{"ecs", "update-service", "--cluster", "staging", "--service", "api", "--force-new-deployment"}, ""},
		{"an option with =", Args{"autoscaling", "set-desired-capacity", "--auto-scaling-group-name=api", "--desired-capacity=3"}, ""},
		{"an ARN in the account", Args{"ecs", "update-service", "--cluster", "arn:aws:ecs:us-west-2:123456789012:cluster/staging",
			"--service", "api", "--force-new-deployment"}, ""},
		{"a queue in the account", Args{"sqs", "purge-queue", "--queue-url", "https://sqs.us-west-2.amazonaws.com/123456789012/jobs"}, ""},
		{"output shaping", Args{"ecs", "update-service", "--cluster", "api", "--service", "api", "--query", "service.status", "--output", "text"}, ""},
		{"ssm get-parameter", Args{"ssm", "get-parameter", "--name", "/api/flag"}, "is not an operation a grant covers"},
		{"a task definition revision", Args{"ecs", "update-service", "--cluster", "api", "--service", "api", "--task-definition", "api:42"}, ""},
		{"a task definition ARN", Args{"ecs", "update-service", "--cluster", "api", "--service", "api",
			"--task-definition", "arn:aws:ecs:us-west-2:123456789012:task-definition/api:42"}, ""},
		{"another account's task definition", Args{"ecs", "update-service", "--cluster", "api", "--service", "api",
			"--task-definition", "arn:aws:ecs:us-west-2:210987654321:task-definition/api:42"}, "names account 210987654321"},
		{"another region's task definition", Args{"ecs", "update-service", "--cluster", "api", "--service", "api",
			"--task-definition", "arn:aws:ecs:us-east-1:123456789012:task-definition/api:42"}, `is in region "us-east-1", not us-west-2`},
		{"another region's cluster", Args{"ecs", "update-service", "--cluster", "arn:aws:ecs:eu-west-1:123456789012:cluster/staging",
			"--service", "api"}, `is in region "eu-west-1"`},
		{"a task definition with a path", Args{"ecs", "update-service", "--cluster", "api", "--service", "api", "--task-definition", "api:../x"}, "is not a plain value"},

		{"an operation not on the list", Args{"lambda", "invoke", "--function-name", "f", "/Users/ben/.ssh/config"}, "aws lambda invoke is not an operation a grant covers"},
		{"s3", Args{"s3", "cp", "a", "s3://b"}, "is not an operation a grant covers"},
		{"update-kubeconfig", Args{"eks", "update-kubeconfig", "--name", "x"}, "is not an operation a grant covers"},
		{"a positional argument", Args{"sqs", "purge-queue", "/tmp/out"}, "takes no positional argument"},
		{"an unknown option", Args{"ecs", "update-service", "--cluster", "c", "--service", "s", "--endpoint", "x"}, "--endpoint is not an option"},
		{"an abbreviated option", Args{"ecs", "update-service", "--clus", "c"}, "--clus is not an option"},
		{"cli-input-json", Args{"ecs", "update-service", "--cli-input-json", `{"cluster":"c"}`}, "--cli-input-json is not an option"},
		{"cli-input-yaml", Args{"ecs", "update-service", "--cli-input-yaml", "file://x.yaml"}, "--cli-input-yaml is not an option"},
		{"generate-cli-skeleton", Args{"ecs", "update-service", "--generate-cli-skeleton", "output"}, "--generate-cli-skeleton is not an option"},
		{"a JSON value", Args{"ecs", "update-service", "--cluster", `{"a":1}`, "--service", "s"}, "is not a plain value"},
		{"a shorthand value", Args{"ecs", "update-service", "--cluster", "Name=c,Other=d", "--service", "s"}, "is not a plain value"},
		{"a unicode-escaped account", Args{"ecs", "update-service", "--cluster",
			`arn:aws:ecs:us-west-2:\u0032\u0031\u0030987654321:cluster/x`, "--service", "s"}, "is not a plain value"},
		{"another account's ARN", Args{"ecs", "update-service", "--cluster", "arn:aws:ecs:us-west-2:210987654321:cluster/staging",
			"--service", "api"}, "names account 210987654321"},
		{"another account's queue", Args{"sqs", "purge-queue", "--queue-url", "https://sqs.us-west-2.amazonaws.com/210987654321/jobs"}, "names account 210987654321"},
		{"an ARN with no account", Args{"ecs", "update-service", "--cluster", "arn:aws:ecs:us-west-2::cluster/x", "--service", "s"}, "is not a plain value"},
		{"a file", Args{"ecs", "update-service", "--cluster", "file:///etc/passwd", "--service", "api"}, "is not a plain value"},
		{"a switch given a value", Args{"ecs", "update-service", "--force-new-deployment=true"}, "takes no value"},
		{"a value that is a flag", Args{"ecs", "update-service", "--cluster", "--service", "s"}, "--cluster needs a value"},
		{"a value at the end", Args{"ecs", "update-service", "--cluster"}, "--cluster needs a value"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := CheckAWSCall(tt.args, account, "us-west-2")
			if tt.err == "" && err != nil || tt.err != "" && (err == nil || !strings.Contains(err.Error(), tt.err)) {
				t.Fatalf("got %v, want %q", err, tt.err)
			}
		})
	}
}

func TestEveryGrantableAWSOperationIsAWrite(t *testing.T) {
	for _, op := range GrantableAWSOperations() {
		service, operation, _ := strings.Cut(op, ":")
		if !awsWordPattern.MatchString(service) || !awsWordPattern.MatchString(operation) {
			t.Errorf("%s is not service:operation", op)
		}
	}
}
