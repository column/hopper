package run

import (
	"strings"
	"testing"
)

func TestPlanRead(t *testing.T) {
	aws := func(args ...string) Step {
		return Step{Tool: ToolAWS, Target: Target{Profile: "staging", Region: "us-west-2"}, Args: args}
	}
	kubectl := func(args ...string) Step {
		return Step{Tool: ToolKubectl, Target: Target{Context: "eks-staging", Namespace: "api"}, Args: args}
	}
	terraform := func(args ...string) Step {
		return Step{Tool: ToolTerraform, Target: Target{Repo: TerraformRepo, Ref: strings.Repeat("a", 40), Root: "terraform/waf"}, Args: args}
	}
	tests := []struct {
		name string
		site Site
		step Step
		want string
	}{
		{"aws get", SiteLaptop, aws("sts", "get-caller-identity"), ""},
		{"aws describe with options", SiteBastion, aws("ec2", "describe-instances", "--filters", "Name=tag:app,Values=api", "--output", "json"), ""},
		{"aws list with a switch", SiteLaptop, aws("wafv2", "list-web-acls", "--scope=REGIONAL", "--no-paginate"), ""},
		{"aws write", SiteLaptop, aws("ec2", "terminate-instances", "--instance-ids", "i-1"), "is not a describe, list or get"},
		{"aws secret value", SiteLaptop, aws("secretsmanager", "get-secret-value", "--secret-id", "x"), "secret or a credential"},
		{"aws listing secrets", SiteLaptop, aws("secretsmanager", "list-secrets"), "secret or a credential"},
		{"aws login", SiteLaptop, aws("ecr", "get-login-password"), "secret or a credential"},
		{"aws session token", SiteLaptop, aws("sts", "get-session-token"), "secret or a credential"},
		{"aws decrypted parameter", SiteLaptop, aws("ssm", "get-parameter", "--name", "x", "--with-decryption"), "--with-decryption"},
		{"aws object to a file", SiteLaptop, aws("s3api", "get-object", "--bucket", "b", "--key", "k", "out"), "write a local file"},
		{"aws positional", SiteLaptop, aws("ec2", "describe-instances", "out"), "positional argument"},
		{"aws local file", SiteLaptop, aws("ec2", "describe-instances", "--filters", "file:///etc/passwd"), "reads a local file"},
		{"aws input json", SiteLaptop, aws("ec2", "describe-instances", "--cli-input-json", "{}"), "--cli-input-json"},
		{"aws decryption abbreviated", SiteLaptop, aws("ssm", "get-parameter", "--name", "x", "--with-d"), "--with-decryption"},
		{"aws decryption abbreviated with a value", SiteLaptop, aws("ssm", "get-parameters", "--names", "x", "--with-decrypt=true"), "--with-decryption"},
		{"aws debug abbreviated", SiteLaptop, aws("sts", "get-caller-identity", "--deb"), "--debug"},
		{"aws input json abbreviated", SiteLaptop, aws("ec2", "describe-instances", "--cli-input-j", "{}"), "--cli-input-json"},
		{"aws debug", SiteLaptop, aws("sts", "get-caller-identity", "--debug"), "--debug"},
		{"kubectl captured name", SiteLaptop, kubectl("logs", "{{pod}}"), "filled from an earlier step"},
		{"kubectl get", SiteBastion, kubectl("get", "pods", "-o", "wide"), ""},
		{"kubectl logs", SiteLaptop, kubectl("logs", "deploy/api", "--tail=100"), ""},
		{"kubectl rollout status", SiteBastion, kubectl("rollout", "status", "deploy/api"), ""},
		{"kubectl rollout restart", SiteBastion, kubectl("rollout", "restart", "deploy/api"), "kubectl rollout restart is not a read"},
		{"kubectl delete", SiteLaptop, kubectl("delete", "pod", "api-1"), "kubectl delete is not a read"},
		{"kubectl exec", SiteLaptop, kubectl("exec", "api-1", "--", "ls"), "kubectl exec is not a read"},
		{"kubectl secrets", SiteLaptop, kubectl("get", "secrets", "-o", "yaml"), "may read a secret"},
		{"kubectl secret by slash", SiteLaptop, kubectl("get", "pod/a", "secret/b"), "may read a secret"},
		{"kubectl file", SiteLaptop, kubectl("get", "-f", "manifest.yaml"), "local file"},
		{"kubectl template file", SiteLaptop, kubectl("get", "pods", "-o", "go-template-file=/etc/passwd"), "local file"},
		{"kubectl raw", SiteLaptop, kubectl("get", "--raw", "/api"), "--raw"},
		{"kubectl cluster-info dump", SiteLaptop, kubectl("cluster-info", "dump"), "not a read"},
		{"terraform plan", SiteBastion, terraform("plan"), "a terraform step is never run without a card"},
		{"terraform apply", SiteBastion, terraform("apply", "req_x"), "a terraform step is never run without a card"},
		{"pci", SitePCI, kubectl("get", "pods"), "site pci is never run without a card"},
		{"proxy", SiteProxy, Step{Tool: ToolHTTP}, "site proxy is never run without a card"},
		{"script", SiteLaptop, Step{Tool: ToolScript, File: "x.sh"}, "a script step is never run without a card"},
		{"gh", SiteLaptop, Step{Tool: ToolGH}, "a gh step is never run without a card"},
		{"depot", SiteLaptop, Step{Tool: ToolDepot}, "a depot step is never run without a card"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cmd Command
			if tt.step.Tool == ToolKubectl {
				var err error
				if cmd, err = composeKubectl(tt.step.Target, tt.step.Args); err != nil {
					t.Fatalf("compose: %v", err)
				}
			}
			err := PlanRead(tt.site, tt.step, cmd)
			switch {
			case tt.want == "" && err != nil:
				t.Fatalf("PlanRead: %v, want a read", err)
			case tt.want != "" && (err == nil || !strings.Contains(err.Error(), tt.want)):
				t.Fatalf("PlanRead: %v, want %q", err, tt.want)
			}
		})
	}
}
