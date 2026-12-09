package run

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

const awsConfig = `[default]
region = us-west-2
sso_account_id = 539749253309
sso_role_name = AWSAdministratorAccess

# Comments and other sections are skipped.
[profile prod]
sso_session = column
sso_account_id = 539749253309
sso_role_name = AWSAdministratorAccess
[sso-session column]
sso_region = us-west-2
sso_account_id = 111111111111
[profile staging]
sso_session = column
sso_account_id = 420108642720
sso_role_name = AWSReadOnlyAccess
s3 =
  sso_account_id = 222222222222
[profile columnctl]
sso_account_id = 539749253309
sso_role_name = AWSReadOnlyAccess
[profile swift-admin]
role_arn = arn:aws:iam::698042716962:role/path/to/bastion-access
credential_source = EcsContainer
[profile prod-db-auth]
role_arn = arn:aws:iam::539749253309:role/Column_bdoyle_DBAccessRole
sso_session = column
[profile static]
aws_access_key_id = AKIAEXAMPLE
[profile half-sso]
sso_account_id = 420108642720
[profile bad-account]
sso_account_id = 4201
sso_role_name = Admin
[profile bad-arn]
role_arn = arn:aws:iam::42:role/x
`

const kubeconfigOne = `apiVersion: v1
kind: Config
current-context: eks-prod
clusters:
- name: eks-staging
  cluster:
    server: https://eks-staging.example.ts.net
- name: arn:aws:eks:us-west-2:378587207761:cluster/napier
  cluster:
    server: https://ABC.gr7.us-west-2.eks.amazonaws.com
    certificate-authority-data: AAAA
contexts:
- name: eks-staging
  context:
    cluster: eks-staging
    user: tailscale-auth-eks-staging
- name: eks-napier
  context:
    cluster: arn:aws:eks:us-west-2:378587207761:cluster/napier
    namespace: kube-system
- name: dangling
  context:
    cluster: gone
users:
- name: tailscale-auth-eks-staging
  user:
    token: unused
`

const kubeconfigTwo = `contexts:
- name: eks-staging
  context:
    cluster: other
- name: eks-prod
  context:
    cluster: eks-prod
clusters:
- name: eks-prod
  cluster:
    server: https://eks-prod.example.ts.net
`

func testResolver(t *testing.T) Resolver {
	t.Helper()
	aws, err := ParseAWSConfig("aws-config", []byte(awsConfig))
	if err != nil {
		t.Fatalf("parse aws config: %v", err)
	}
	var kube KubeConfig
	if err := kube.AddKubeconfig("one", []byte(kubeconfigOne)); err != nil {
		t.Fatal(err)
	}
	if err := kube.AddKubeconfig("two", []byte(kubeconfigTwo)); err != nil {
		t.Fatal(err)
	}
	return Resolver{AWS: aws, Kube: kube}
}

func TestResolve(t *testing.T) {
	r := testResolver(t)
	tests := []struct {
		name string
		step Step
		want Resolved
	}{
		{
			name: "an SSO profile",
			step: Step{Tool: ToolAWS, Target: Target{Profile: "staging", Region: "us-west-2"}, Args: Args{"eks", "list-clusters"}},
			want: Resolved{AccountID: "420108642720", AccountName: "staging", Role: "AWSReadOnlyAccess", Region: "us-west-2"},
		},
		{
			name: "a second profile for an account is named after the first",
			step: Step{Tool: ToolAWS, Target: Target{Profile: "columnctl", Region: "us-east-1"}, Args: Args{"eks", "list-clusters"}},
			want: Resolved{AccountID: "539749253309", AccountName: "prod", Role: "AWSReadOnlyAccess", Region: "us-east-1"},
		},
		{
			name: "default is named after the first profile for its account",
			step: Step{Tool: ToolAWS, Target: Target{Profile: "default", Region: "us-west-2"}, Args: Args{"eks", "list-clusters"}},
			want: Resolved{AccountID: "539749253309", AccountName: "prod", Role: "AWSAdministratorAccess", Region: "us-west-2"},
		},
		{
			name: "role_arn wins over SSO fields",
			step: Step{Tool: ToolAWS, Target: Target{Profile: "prod-db-auth", Region: "us-west-2"}, Args: Args{"rds", "x"}},
			want: Resolved{AccountID: "539749253309", AccountName: "prod", Role: "Column_bdoyle_DBAccessRole", Region: "us-west-2"},
		},
		{
			name: "a role with a path",
			step: Step{Tool: ToolAWS, Target: Target{Profile: "swift-admin", Region: "us-west-2"}, Args: Args{"ec2", "x"}},
			want: Resolved{AccountID: "698042716962", AccountName: "swift-admin", Role: "bastion-access", Region: "us-west-2"},
		},
		{
			name: "a context with no namespace uses default",
			step: Step{Tool: ToolKubectl, Target: Target{Context: "eks-staging"}, Args: Args{"get", "pods"}},
			want: Resolved{Context: "eks-staging", Cluster: "eks-staging", Server: "https://eks-staging.example.ts.net", Namespace: "default"},
		},
		{
			name: "the context's own namespace",
			step: Step{Tool: ToolKubectl, Target: Target{Context: "eks-napier"}, Args: Args{"get", "pods"}},
			want: Resolved{Context: "eks-napier", Cluster: "arn:aws:eks:us-west-2:378587207761:cluster/napier", Server: "https://ABC.gr7.us-west-2.eks.amazonaws.com", Namespace: "kube-system"},
		},
		{
			name: "the target's namespace wins",
			step: Step{Tool: ToolKubectl, Target: Target{Context: "eks-napier", Namespace: "napier"}, Args: Args{"get", "pods"}},
			want: Resolved{Context: "eks-napier", Cluster: "arn:aws:eks:us-west-2:378587207761:cluster/napier", Server: "https://ABC.gr7.us-west-2.eks.amazonaws.com", Namespace: "napier"},
		},
		{
			name: "-A",
			step: Step{Tool: ToolKubectl, Target: Target{Context: "eks-napier"}, Args: Args{"get", "pods", "-A"}},
			want: Resolved{Context: "eks-napier", Cluster: "arn:aws:eks:us-west-2:378587207761:cluster/napier", Server: "https://ABC.gr7.us-west-2.eks.amazonaws.com", Namespace: "*"},
		},
		{
			name: "the first kubeconfig to define a context wins, and later files add to it",
			step: Step{Tool: ToolKubectl, Target: Target{Context: "eks-prod"}, Args: Args{"get", "pods"}},
			want: Resolved{Context: "eks-prod", Cluster: "eks-prod", Server: "https://eks-prod.example.ts.net", Namespace: "default"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cmd, err := composeOne(tt.step)
			if err != nil {
				t.Fatalf("compose: %v", err)
			}
			got, err := r.Resolve(tt.step, cmd)
			if err != nil {
				t.Fatalf("resolve: %v", err)
			}
			if got != tt.want {
				t.Errorf("got  %+v\nwant %+v", got, tt.want)
			}
		})
	}
}

func TestResolveNeverGuesses(t *testing.T) {
	r := testResolver(t)
	tests := []struct {
		name   string
		target Target
		want   string
	}{
		{"an unknown profile", Target{Profile: "prod-admin", Region: "us-west-2"}, `profile "prod-admin" is not in aws-config`},
		{"a profile spelt with another case", Target{Profile: "Staging", Region: "us-west-2"}, `profile "Staging" is not in aws-config`},
		{"an sso-session is not a profile", Target{Profile: "column", Region: "us-west-2"}, `profile "column" is not in aws-config`},
		{"static keys name no account", Target{Profile: "static", Region: "us-west-2"}, `profile "static" in aws-config names no account`},
		{"an account with no role", Target{Profile: "half-sso", Region: "us-west-2"}, `profile "half-sso" in aws-config names no account`},
		{"a malformed account ID", Target{Profile: "bad-account", Region: "us-west-2"}, "names no account"},
		{"a malformed role ARN", Target{Profile: "bad-arn", Region: "us-west-2"}, "names no account"},
		{"an unknown context", Target{Context: "eks-prod-west"}, `context "eks-prod-west" is not in one, two`},
		{"a context whose cluster is missing", Target{Context: "dangling"}, `context "dangling" names cluster "gone", which is not in one, two`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			step := Step{Tool: ToolAWS, Target: tt.target, Args: Args{"eks", "list-clusters"}}
			if tt.target.Context != "" {
				step = Step{Tool: ToolKubectl, Target: tt.target, Args: Args{"get", "pods"}}
			}
			cmd, err := composeOne(step)
			if err != nil {
				t.Fatalf("compose: %v", err)
			}
			_, err = r.Resolve(step, cmd)
			if err == nil {
				t.Fatal("resolved; want an error")
			}
			if !errors.Is(err, validate.ErrInvalid) {
				t.Errorf("err = %v; want a validation error", err)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %q\nwant it to contain %q", err, tt.want)
			}
		})
	}
}

func TestParseAWSConfigRefusesADuplicateProfile(t *testing.T) {
	_, err := ParseAWSConfig("cfg", []byte("[profile prod]\nsso_account_id = 539749253309\n[profile prod]\nsso_account_id = 420108642720\n"))
	if err == nil || !strings.Contains(err.Error(), `line 3: profile "prod" is defined twice`) {
		t.Errorf("err = %v", err)
	}
}

func TestLoadLocalResolverReadsTheFilesTheCLIsRead(t *testing.T) {
	dir := t.TempDir()
	awsPath := filepath.Join(dir, "aws-config")
	one, two := filepath.Join(dir, "one"), filepath.Join(dir, "two")
	for path, body := range map[string]string{awsPath: awsConfig, one: kubeconfigOne, two: kubeconfigTwo} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("AWS_CONFIG_FILE", awsPath)
	t.Setenv("KUBECONFIG", strings.Join([]string{one, filepath.Join(dir, "missing"), two}, string(os.PathListSeparator)))

	r, err := LoadLocalResolver()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	if p, err := r.AWS.profile("staging"); err != nil || p.AccountID != "420108642720" {
		t.Errorf("staging = %+v, %v", p, err)
	}
	if got, err := r.Kube.resolve("eks-prod", ""); err != nil || got.Cluster != "eks-prod" {
		t.Errorf("eks-prod = %+v, %v", got, err)
	}
	if want := []string{one, two}; strings.Join(r.Kube.Sources, ",") != strings.Join(want, ",") {
		t.Errorf("sources = %v, want %v", r.Kube.Sources, want)
	}
}

func TestRemoteResolverUsesOnlyWhatTheOtherMachineReported(t *testing.T) {
	r := RemoteResolver("the bastion's config", []AWSProfile{
		{Name: "default", AccountID: "539749253309", Role: "bastion-access"},
		{Name: "prod", AccountID: "539749253309", Role: "bastion-access"},
		{Name: "odd", AccountID: "5397", Role: "bastion-access"},
	}, []string{"eks-prod"})

	got, err := r.Resolve(Step{Tool: ToolAWS, Target: Target{Profile: "default", Region: "us-west-2"}}, Command{})
	if err != nil || got.AccountName != "prod" || got.Role != "bastion-access" {
		t.Errorf("default = %+v, %v; want the account named after prod", got, err)
	}
	if _, err := r.Resolve(Step{Tool: ToolAWS, Target: Target{Profile: "odd"}}, Command{}); !errors.Is(err, validate.ErrInvalid) {
		t.Errorf("a profile with no 12-digit account resolved: %v", err)
	}
	got, err = r.Resolve(Step{Tool: ToolKubectl, Target: Target{Context: "eks-prod"}}, Command{})
	if err != nil || got != (Resolved{Context: "eks-prod"}) {
		t.Errorf("kubectl = %+v, %v; want the context and no guessed namespace", got, err)
	}
	if _, err := r.Resolve(Step{Tool: ToolKubectl, Target: Target{Context: "eks-staging"}}, Command{}); err == nil || !strings.Contains(err.Error(), "the bastion's config") {
		t.Errorf("unknown context = %v", err)
	}
}
