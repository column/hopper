package pci

import (
	"strings"
	"testing"
)

type classCase struct {
	name string
	step Step
	want Class
	row  string
}

func aws(args ...string) Step { return Step{Tool: "aws", Args: args} }

func kube(namespace string, args ...string) Step {
	return Step{Tool: "kubectl", Namespace: namespace, Args: args}
}

func runCases(t *testing.T, cases []classCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			v := Classify(c.step)
			if v.Class != c.want || c.row != "" && v.Row != c.row {
				t.Fatalf("Classify(%v) = %v, want %s %s", c.step, v, c.want, c.row)
			}
			if v.Reason == "" {
				t.Fatalf("Classify(%v) gave no reason", c.step)
			}
		})
	}
}

func TestAWSAllowTable(t *testing.T) {
	runCases(t, []classCase{
		{"A1 caller identity", aws("sts", "get-caller-identity"), Allow, "A1"},
		{"A2 eks describe", aws("eks", "describe-cluster", "--name", "pci-prod-west"), Allow, "A2"},
		{"A2 eks list", aws("eks", "list-nodegroups", "--cluster-name", "x"), Allow, "A2"},
		{"A3 ec2 describe", aws("ec2", "describe-instances", "--filters", "Name=tag:x,Values=y"), Allow, "A3"},
		{"A4 elbv2", aws("elbv2", "describe-target-health", "--target-group-arn", "arn:aws:x"), Allow, "A4"},
		{"A4 autoscaling", aws("autoscaling", "describe-auto-scaling-groups"), Allow, "A4"},
		{"A4 rds describe", aws("rds", "describe-db-instances"), Allow, "A4"},
		{"A4 ecr images", aws("ecr", "list-images", "--repository-name", "x"), Allow, "A4"},
		{"A4 acm", aws("acm", "list-certificates"), Allow, "A4"},
		{"A4 cloudwatch metrics", aws("cloudwatch", "get-metric-statistics", "--metric-name", "CPU"), Allow, "A4"},
		{"A4 cloudwatch alarms", aws("cloudwatch", "describe-alarms"), Allow, "A4"},
		{"A5 iam get", aws("iam", "get-role", "--role-name", "x"), Allow, "A5"},
		{"A5 kms describe", aws("kms", "describe-key", "--key-id", "alias/x"), Allow, "A5"},
		{"A5 kms policy", aws("kms", "get-key-policy", "--key-id", "x"), Allow, "A5"},
		{"A5 s3api buckets", aws("s3api", "list-buckets"), Allow, "A5"},
		{"A5 bucket policy", aws("s3api", "get-bucket-policy", "--bucket", "x"), Allow, "A5"},
		{"A5 log groups", aws("logs", "describe-log-groups"), Allow, "A5"},
		{"query and output are fine", aws("ec2", "describe-vpcs", "--query", "Vpcs[].VpcId", "--output", "json"), Allow, "A3"},
		{"case does not dodge", aws("STS", "Get-Caller-Identity"), Allow, "A1"},
	})
}

func TestAWSAskRulings(t *testing.T) {
	runCases(t, []classCase{
		{"A6 payment-cryptography list-keys", aws("payment-cryptography", "list-keys"), Ask, "A6"},
		{"A6 payment-cryptography get-alias", aws("payment-cryptography", "get-alias", "--alias-name", "x"), Ask, "A6"},
		{"A7 guardduty", aws("guardduty", "get-findings", "--detector-id", "x"), Ask, "A7"},
		{"A7 cloudtrail", aws("cloudtrail", "lookup-events"), Ask, "A7"},
		{"iam credential report", aws("iam", "get-credential-report"), Ask, ""},
		{"unknown op", aws("ec2", "modify-instance-attribute"), Ask, ""},
		{"unlisted ec2 describe", aws("ec2", "describe-verified-access-trust-providers"), Ask, ""},
		{"unlisted elbv2 describe", aws("elbv2", "describe-listeners"), Ask, ""},
		{"unlisted rds describe", aws("rds", "describe-db-log-files"), Ask, ""},
		{"unlisted eks describe", aws("eks", "describe-identity-provider-config"), Ask, ""},
		{"unknown service", aws("lightsail", "get-instances"), Ask, ""},
		{"write asks", aws("eks", "update-nodegroup-config"), Ask, ""},
		{"too short", aws("sts"), Ask, ""},
		{"file input", aws("ec2", "describe-instances", "--cli-input-json", "file://x.json"), Ask, "A3"},
		{"file url in value", aws("ec2", "describe-instances", "--filters", "file:///etc/passwd"), Ask, "A3"},
		{"fileb", aws("ec2", "describe-instances", "--x", "fileb://y"), Ask, "A3"},
		{"endpoint prefix", aws("ec2", "describe-instances", "--endp", "https://evil"), Ask, "A3"},
		{"debug", aws("sts", "get-caller-identity", "--debug"), Ask, "A1"},
		{"cli input yaml prefix", aws("sts", "get-caller-identity", "--cli-input-y=x"), Ask, "A1"},
		{"skeleton", aws("sts", "get-caller-identity", "--generate-cli-skeleton"), Ask, "A1"},
		{"no verify ssl", aws("sts", "get-caller-identity", "--no-verify-ssl"), Ask, "A1"},
		{"ca bundle", aws("sts", "get-caller-identity", "--ca-bundle", "x"), Ask, "A1"},
	})
}

func TestAWSNeverTable(t *testing.T) {
	runCases(t, []classCase{
		{"B1 secret value", aws("secretsmanager", "get-secret-value", "--secret-id", "x"), Never, "B1"},
		{"B1 batch secret", aws("secretsmanager", "batch-get-secret-value"), Never, "B1"},
		{"B1 ssm parameter", aws("ssm", "get-parameter", "--name", "x"), Never, "B1"},
		{"B1 ssm parameters by path", aws("ssm", "get-parameters-by-path", "--path", "/"), Never, "B1"},
		{"B2 kms decrypt", aws("kms", "decrypt"), Never, "B2"},
		{"B2 kms data key", aws("kms", "generate-data-key-without-plaintext"), Never, "B2"},
		{"B2 kms sign", aws("kms", "sign"), Never, "B2"},
		{"B2 payment data plane", aws("payment-cryptography-data", "encrypt-data"), Never, "B2"},
		{"B2 export key", aws("payment-cryptography", "export-key"), Never, "B2"},
		{"B3 s3 cp", aws("s3", "cp", "s3://x/y", "-"), Never, "B3"},
		{"B3 s3 ls", aws("s3", "ls", "s3://x"), Never, "B3"},
		{"B3 get-object", aws("s3api", "get-object", "--bucket", "x", "--key", "y", "out"), Never, "B3"},
		{"B3 list-objects-v2", aws("s3api", "list-objects-v2", "--bucket", "x"), Never, "B3"},
		{"B3 select", aws("s3api", "select-object-content"), Never, "B3"},
		{"B4 log events", aws("logs", "get-log-events"), Never, "B4"},
		{"B4 filter", aws("logs", "filter-log-events"), Never, "B4"},
		{"B4 insights", aws("logs", "start-query"), Never, "B4"},
		{"B4 tail", aws("logs", "tail", "x"), Never, "B4"},
		{"B4 log record", aws("logs", "get-log-record", "--log-record-pointer", "p"), Never, "B4"},
		{"B4 log object", aws("logs", "get-log-object"), Never, "B4"},
		{"B4 rds log", aws("rds", "download-db-log-file-portion"), Never, "B4"},
		{"B5 rds-data", aws("rds-data", "execute-statement"), Never, "B5"},
		{"B5 rds token", aws("rds", "generate-db-auth-token"), Never, "B5"},
		{"B5 pi", aws("pi", "describe-dimension-keys"), Never, "B5"},
		{"B5 dynamodb scan", aws("dynamodb", "scan", "--table-name", "x"), Never, "B5"},
		{"B8 ecr password", aws("ecr", "get-login-password"), Never, "B8"},
		{"B8 eks token", aws("eks", "get-token", "--cluster-name", "x"), Never, "B8"},
		{"B8 assume role", aws("sts", "assume-role"), Never, "B8"},
		{"B8 assume role saml", aws("sts", "assume-role-with-saml"), Never, "B8"},
		{"B8 session token", aws("sts", "get-session-token"), Never, "B8"},
		{"B8 ssm session", aws("ssm", "start-session", "--target", "i-1"), Never, "B8"},
		{"B8 password data", aws("ec2", "get-password-data"), Never, "B8"},
		{"B9 user data", aws("ec2", "describe-instance-attribute", "--attribute", "userData"), Never, "B9"},
		{"B9 console output", aws("ec2", "get-console-output"), Never, "B9"},
		{"B9 lambda", aws("lambda", "get-function-configuration"), Never, "B9"},
		{"B9 launch configurations", aws("autoscaling", "describe-launch-configurations"), Never, "B9"},
		{"B9 spot fleet", aws("ec2", "describe-spot-fleet-requests"), Never, "B9"},
		{"B9 spot instances", aws("ec2", "describe-spot-instance-requests"), Never, "B9"},
		{"B8 vpn psk", aws("ec2", "describe-vpn-connections"), Never, "B8"},
		{"B10 launch template versions", aws("ec2", "describe-launch-template-versions"), Never, "B10"},
		{"B10 task definition", aws("ecs", "describe-task-definition"), Never, "B10"},
		{"B10 stacks", aws("cloudformation", "describe-stacks"), Never, "B10"},
		{"B12 waf samples", aws("wafv2", "get-sampled-requests"), Never, "B12"},
		{"case does not dodge never", aws("SecretsManager", "GET-SECRET-VALUE"), Never, "B1"},
		{"never wins over unsafe args", aws("kms", "decrypt", "--cli-input-json", "file://x"), Never, "B2"},
	})
}

func TestKubectlAllowTable(t *testing.T) {
	runCases(t, []classCase{
		{"get pods", kube("app", "get", "pods"), Allow, "A8"},
		{"get pods wide", kube("app", "get", "pods", "-o", "wide"), Allow, "A8"},
		{"get deploy yaml", kube("app", "get", "deployment", "api", "-o", "yaml"), Allow, "A8"},
		{"-o= form", kube("app", "get", "pods", "-o=json"), Allow, "A8"},
		{"--output= form", kube("app", "get", "pods", "--output=name"), Allow, "A8"},
		{"two kinds", kube("app", "get", "deployments,pods"), Allow, "A8"},
		{"type/name", kube("app", "get", "pod/api-1", "deployment/api"), Allow, "A8"},
		{"selector", kube("app", "get", "pods", "-l", "app=api", "--field-selector", "status.phase=Running"), Allow, "A8"},
		{"all namespaces", kube("*", "get", "pods", "-A"), Allow, "A8"},
		{"nodes", kube("", "get", "nodes", "--show-labels"), Allow, "A8"},
		{"karpenter", kube("", "get", "nodeclaims"), Allow, "A8"},
		{"events sorted", kube("app", "get", "events", "--sort-by", ".lastTimestamp"), Allow, "A8"},
		{"describe pod", kube("app", "describe", "pod", "api-1"), Allow, "A8"},
		{"top pods", kube("app", "top", "pods", "--containers"), Allow, "A8"},
		{"top node", kube("", "top", "node", "ip-10-0-0-1.ec2.internal"), Allow, "A8"},
		{"rollout status", kube("app", "rollout", "status", "deployment/api", "--timeout", "60s"), Allow, "A8"},
		{"rollout status timeout=", kube("app", "rollout", "status", "deployment/api", "--timeout=10m"), Allow, "A8"},
		{"rollout status no watch", kube("app", "rollout", "status", "deployment/api", "--watch=false"), Allow, "A8"},
		{"rollout history", kube("app", "rollout", "history", "deployment", "api"), Allow, "A8"},
		{"version", kube("", "version", "-o", "json"), Allow, "A8"},
		{"api-resources", kube("", "api-resources", "--namespaced"), Allow, "A8"},
		{"explain", kube("", "explain", "pods.spec.containers"), Allow, "A8"},
		{"explain secrets is schema", kube("", "explain", "secrets"), Allow, "A8"},
		{"auth can-i", kube("app", "auth", "can-i", "get", "pods"), Allow, "A8"},
		{"auth can-i secrets is a yes or no", kube("app", "auth", "can-i", "get", "secrets"), Allow, "A8"},
		{"--", kube("app", "get", "pods", "--", "api-1"), Allow, "A8"},
		{"A10 logs in kube-system", kube("kube-system", "logs", "coredns-abc"), Allow, "A10"},
		{"A10 logs in karpenter", kube("karpenter", "logs", "deployment/karpenter", "--tail", "200", "-c", "controller"), Allow, "A10"},
		{"A10 logs since", kube("tailscale", "logs", "operator-1", "--since=1h", "--timestamps"), Allow, "A10"},
	})
}

func TestKubectlAskRulings(t *testing.T) {
	runCases(t, []classCase{
		{"A9 configmaps", kube("app", "get", "configmaps"), Ask, "A9"},
		{"A9 cm short", kube("app", "get", "cm", "x", "-o", "yaml"), Ask, "A9"},
		{"A9 configmap in a list", kube("app", "get", "pods,configmap"), Ask, "A9"},
		{"A9 describe configmap", kube("app", "describe", "configmap/x"), Ask, "A9"},
		{"short kind asks", kube("app", "get", "deploy"), Ask, "A8"},
		{"short kind po", kube("app", "get", "po"), Ask, "A8"},
		{"group suffix asks", kube("app", "get", "deployments.apps"), Ask, "A8"},
		{"crd asks", kube("app", "get", "certificates"), Ask, "A8"},
		{"roles ask", kube("app", "get", "roles"), Ask, "A8"},
		{"jsonpath", kube("app", "get", "pods", "-o", "jsonpath={.items[*].metadata.name}"), Ask, "A8"},
		{"go-template", kube("app", "get", "pods", "-o=go-template-file=/etc/passwd"), Ask, "A8"},
		{"template flag", kube("app", "get", "pods", "--template", "x"), Ask, "A8"},
		{"custom columns", kube("app", "get", "pods", "-o", "custom-columns-file=x"), Ask, "A8"},
		{"clustered short flags", kube("app", "get", "pods", "-oyaml"), Ask, "A8"},
		{"watch", kube("app", "get", "pods", "-w"), Ask, "A8"},
		{"watch long", kube("app", "get", "pods", "--watch"), Ask, "A8"},

		{"no kind", kube("app", "get"), Ask, "A8"},
		{"odd name", kube("app", "get", "pods", "a b"), Ask, "A8"},
		{"mixed type/name", kube("app", "get", "pod/x", "y"), Ask, "A8"},
		{"flag missing value", kube("app", "get", "pods", "-l"), Ask, "A8"},
		{"bool with value", kube("app", "get", "pods", "--show-labels=yes"), Ask, "A8"},
		{"top three args", kube("", "top", "pod", "a", "b"), Ask, "A8"},
		{"rollout restart", kube("app", "rollout", "restart", "deployment/api"), Ask, ""},
		{"rollout status watches forever", kube("app", "rollout", "status", "deployment/api"), Ask, "A8"},
		{"rollout status timeout 0", kube("app", "rollout", "status", "deployment/api", "--timeout=0"), Ask, "A8"},
		{"rollout status timeout too long", kube("app", "rollout", "status", "deployment/api", "--timeout", "1h"), Ask, "A8"},
		{"rollout status watch true", kube("app", "rollout", "status", "deployment/api", "--watch=true"), Ask, "A8"},
		{"rollout status watch false then true", kube("app", "rollout", "status", "deployment/api", "--watch=false", "-w"), Ask, "A8"},
		{"rollout status timeout then 0", kube("app", "rollout", "status", "deployment/api", "--timeout=1m", "--timeout=0s"), Ask, "A8"},
		{"rollout status of a pod", kube("app", "rollout", "status", "pod/x"), Ask, "A8"},
		{"version takes no args", kube("", "version", "x"), Ask, "A8"},
		{"delete", kube("app", "delete", "pod", "x"), Ask, ""},
		{"scale", kube("app", "scale", "deployment/api", "--replicas", "3"), Ask, ""},
		{"apply", kube("app", "apply", "--server-side"), Ask, ""},
		{"events command", kube("app", "events"), Ask, ""},
		{"empty", kube("app"), Ask, ""},
		{"logs follow", kube("kube-system", "logs", "coredns-abc", "-f"), Ask, "A10"},
		{"logs selector all", kube("kube-system", "logs", "-l", "app=x", "--all-containers"), Ask, "A10"},
		{"logs three args", kube("kube-system", "logs", "a", "b", "c"), Ask, "A10"},
		{"captured name", kube("app", "get", "pods", "{{pod}}"), Ask, "A8"},
		{"captured aws value", aws("ec2", "describe-instances", "--instance-ids", "{{id}}"), Ask, "A3"},
	})
}

func TestKubectlNeverTable(t *testing.T) {
	runCases(t, []classCase{
		{"get secrets", kube("app", "get", "secrets"), Never, "B6"},
		{"get secret singular", kube("app", "get", "secret", "x"), Never, "B6"},
		{"secret/x", kube("app", "get", "secret/x"), Never, "B6"},
		{"secret/x yaml", kube("app", "get", "secret/x", "-o", "yaml"), Never, "B6"},
		{"secrets.v1", kube("app", "get", "secrets.v1"), Never, "B6"},
		{"secrets with group", kube("app", "get", "secrets.v1."), Never, "B6"},
		{"deploy,secret", kube("app", "get", "deploy,secret"), Never, "B6"},
		{"upper case", kube("app", "get", "Secrets"), Never, "B6"},
		{"describe secret", kube("app", "describe", "secrets", "x"), Never, "B6"},
		{"describe all secrets", kube("*", "describe", "secret", "-A"), Never, "B6"},
		{"secret in a flag value", kube("app", "get", "pods", "--field-selector=secret"), Never, "B6"},
		{"raw", kube("", "get", "--raw", "/api/v1/namespaces/app/secrets"), Never, "B6"},
		{"raw=", kube("", "get", "--raw=/metrics"), Never, "B6"},
		{"cluster-info dump", kube("", "cluster-info", "dump"), Never, "B6"},
		{"get -f", kube("app", "get", "-f", "x.yaml"), Never, "B6"},
		{"get -f url yaml", kube("app", "get", "-f", "https://example.com/object.yaml", "-o", "yaml"), Never, "B6"},
		{"get -f=", kube("app", "get", "-f=x.yaml"), Never, "B6"},
		{"get -fx", kube("app", "get", "-fx.yaml"), Never, "B6"},
		{"get --filename", kube("app", "get", "--filename", "x.yaml"), Never, "B6"},
		{"get --filename=", kube("app", "get", "--filename=x.yaml"), Never, "B6"},
		{"describe -k", kube("app", "describe", "-k", "dir"), Never, "B6"},
		{"get --kustomize", kube("app", "get", "--kustomize=dir"), Never, "B6"},
		{"-Af cluster", kube("", "get", "-Af", "https://example.com/object.yaml", "-o", "yaml"), Never, "B6"},
		{"-Ak cluster", kube("", "get", "-Ak", "dir"), Never, "B6"},
		{"-wf cluster", kube("app", "get", "-wf", "x.yaml"), Never, "B6"},
		{"upper F cluster", kube("app", "get", "-AF", "x.yaml"), Never, "B6"},
		{"value holding f after -l", kube("app", "get", "pods", "-lapp=frontend"), Ask, "A8"},
		{"unknown letter before f", kube("app", "get", "-zf", "x.yaml"), Never, "B6"},
		{"rollout status -f", kube("app", "rollout", "status", "-f", "x.yaml"), Never, "B6"},
		{"apply -f", kube("app", "apply", "-f", "x.yaml"), Never, "B6"},
		{"cluster-info dump with flags", kube("", "cluster-info", "--output-directory", "/tmp/x", "dump"), Never, "B6"},
		{"B7 exec", kube("app", "exec", "api-1", "--", "sh"), Never, "B7"},
		{"B7 cp", kube("app", "cp", "api-1:/x", "x"), Never, "B7"},
		{"B7 port-forward", kube("app", "port-forward", "svc/api", "8080:80"), Never, "B7"},
		{"B7 attach", kube("app", "attach", "api-1"), Never, "B7"},
		{"B7 debug", kube("app", "debug", "node/x"), Never, "B7"},
		{"B7 run", kube("app", "run", "x", "--image", "busybox"), Never, "B7"},
		{"B7 proxy", kube("", "proxy"), Never, "B7"},
		{"B8 create token", kube("app", "create", "token", "api"), Never, "B8"},
		{"B8 create token flags first", kube("app", "create", "--duration=1h", "token", "api"), Never, "B8"},
		{"B8 create token upper case", kube("app", "create", "TOKEN", "api"), Never, "B8"},
		{"A11 logs in an app namespace", kube("cards", "logs", "api-1"), Never, "A11"},
		{"A11 logs in the default namespace", kube("", "logs", "api-1"), Never, "A11"},
		{"A11 logs across namespaces", kube("*", "logs", "-l", "app=x"), Never, "A11"},
		{"B13 http", Step{Tool: "http", Args: []string{"GET", "/cards"}}, Never, "B13"},
		{"B14 terraform", Step{Tool: "terraform", Args: []string{"plan"}}, Never, "B14"},
	})
}

func TestNamesSecret(t *testing.T) {
	for arg, want := range map[string]bool{
		"secret": true, "secrets": true, "secrets.v1": true, "deploy,secret": true, "secret/x": true,
		"--for=secret": true, "secretary": false, "my-secret": false, "pods": false, "x/secrets-cm": false,
	} {
		if got := namesSecret(arg); got != want {
			t.Errorf("namesSecret(%q) = %v, want %v", arg, got, want)
		}
	}
}

func TestVerdictString(t *testing.T) {
	got := Classify(aws("kms", "decrypt")).String()
	if !strings.HasPrefix(got, "never (B2): ") {
		t.Fatalf("String() = %q", got)
	}
}

// TestBypassAttempts are spellings meant to slip a never or ask step past
// the tables. Each must land no lower than its class.
func TestBypassAttempts(t *testing.T) {
	runCases(t, []classCase{
		{"-- before secrets", kube("app", "get", "--", "secrets"), Never, "B6"},
		{"-- before secret/x", kube("app", "get", "pods", "--", "secret/x"), Never, "B6"},
		{"kubeconfig flag first", kube("app", "--kubeconfig=/tmp/k", "get", "secret"), Never, "B6"},
		{"kubeconfig flag then get pods", kube("app", "--kubeconfig=/tmp/k", "get", "pods"), Ask, ""},
		{"kubeconfig flag after", kube("app", "get", "pods", "--kubeconfig=/tmp/k"), Ask, "A8"},
		{"server flag", kube("app", "get", "pods", "--server", "https://x"), Ask, "A8"},
		{"namespace long", kube("app", "get", "pods", "--namespace=kube-system"), Ask, "A8"},
		{"namespace short", kube("app", "get", "pods", "-n", "kube-system"), Ask, "A8"},
		{"namespace clustered", kube("app", "get", "pods", "-nkube-system"), Ask, "A8"},
		{"logs -n into infra from an app namespace", kube("cards", "logs", "-n", "kube-system", "x"), Never, "A11"},
		{"logs --namespace into infra", kube("", "logs", "--namespace=kube-system", "x"), Never, "A11"},
		{"logs -nx into infra", kube("", "logs", "-nkube-system", "x"), Never, "A11"},
		{"logs -A from infra", kube("*", "logs", "x"), Never, "A11"},
		{"logs -- in infra", kube("kube-system", "logs", "--", "coredns-1"), Allow, "A10"},
		{"logs -n out of infra", kube("kube-system", "logs", "-n", "cards", "api-1"), Never, "A11"},
		{"logs --namespace out of infra", kube("kube-system", "logs", "--namespace=cards", "api-1"), Never, "A11"},
		{"logs -A in infra", kube("kube-system", "logs", "-A", "-l", "app=x"), Never, "A11"},
		{"logs --all-namespaces in infra", kube("kube-system", "logs", "--all-namespaces", "-l", "app=x"), Never, "A11"},
		{"logs -An cluster", kube("kube-system", "logs", "-An", "x"), Never, "A11"},
		{"logs -pn cluster", kube("kube-system", "logs", "-pncards", "x"), Never, "A11"},
		{"logs -pf cluster in infra asks", kube("kube-system", "logs", "-pf", "x"), Ask, "A10"},
		{"logs secret flag value", kube("kube-system", "logs", "x", "--selector=secret"), Never, "B6"},
		{"env prefix as command", kube("app", "KUBECONFIG=/tmp/k", "get", "pods"), Ask, ""},
		{"env prefix naming secrets", kube("app", "X=1", "get", "secrets"), Never, "B6"},
		{"double-quoted kind", kube("app", "get", `"secrets"`), Ask, "A8"},
		{"single-quoted kind", kube("app", "get", "'secrets'"), Ask, "A8"},
		{"padded kind", kube("app", "get", " secrets"), Ask, "A8"},
		{"trailing space kind", kube("app", "get", "secrets "), Ask, "A8"},
		{"unicode kind", kube("app", "get", "ѕecrets"), Ask, "A8"},
		{"raw after --", kube("", "get", "--", "--raw=/api"), Never, "B6"},
		{"raw upper case", kube("", "get", "--RAW", "/api"), Never, "B6"},
		{"exec upper case", kube("app", "EXEC", "x"), Never, "B7"},
		{"get upper case", kube("app", "GET", "pods"), Ask, ""},
		{"output after --", kube("app", "get", "pods", "--", "-o", "jsonpath={.x}"), Ask, "A8"},
		{"output repeated", kube("app", "get", "pods", "-o", "yaml", "-o", "go-template={{.x}}"), Ask, "A8"},
		{"short o clustered with yaml", kube("app", "get", "pods", "-oyaml"), Ask, "A8"},
		{"output underscore", kube("app", "get", "pods", "--out_put=jsonpath={.x}"), Ask, "A8"},
		{"rollout with secrets", kube("app", "rollout", "history", "secret/x"), Never, "B6"},
		{"describe all", kube("app", "describe", "all"), Ask, "A8"},
		{"get all", kube("app", "get", "all"), Ask, "A8"},
		{"aws op with suffix", aws("secretsmanager", "get-secret-value-x"), Ask, ""},
		{"aws service alias", aws("s3", "cp", "s3://x", "-"), Never, "B3"},
		{"aws cli-input prefix", aws("sts", "get-caller-identity", "--cli-in", "file://x"), Ask, "A1"},
		{"aws file url upper case", aws("ec2", "describe-instances", "--filters", "FILE://x"), Ask, "A3"},
		{"aws endpoint with =", aws("ec2", "describe-instances", "--endpoint-url=https://x"), Ask, "A3"},
	})
}
