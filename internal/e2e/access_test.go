package e2e

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fakeTools are the AWS CLI, kubectl, curl and mysql as a devbox with the
// right access sees them. FAKE_ALLOW names calls that should be denied but go
// through. Each fails if the environment would point it at other credentials.
var fakeTools = map[string]string{
	"aws": `#!/bin/sh
leaked=$(env | grep '^AWS_' | grep -v -e '^AWS_REGION=' -e '^AWS_DEFAULT_REGION=' | cut -d= -f1 | tr '\n' ' ')
[ -z "$leaked" ] || { echo "fake aws: AWS settings leaked in from the environment: $leaked" >&2; exit 99; }
allowed() { case " ${FAKE_ALLOW:-} " in *" $1 "*) return 0 ;; esac; return 1; }
denied() { echo "An error occurred (AccessDeniedException) when calling the $1 operation: User: arn:aws:sts::123456789012:assumed-role/x is not authorized to perform: $2 with an explicit deny" >&2; exit 254; }
case "$*" in
*"sts get-caller-identity"*)
	echo "{\"Account\": \"123456789012\", \"Arn\": \"arn:aws:sts::123456789012:assumed-role/devbox-readonly-$(id -un)/$(id -un)-devbox\"}" ;;
*"secretsmanager get-secret-value"*)
	allowed get-secret-value && { echo '{"SecretString": "hunter2"}'; exit 0; }
	denied GetSecretValue secretsmanager:GetSecretValue ;;
*"kms generate-data-key"*) denied GenerateDataKey kms:GenerateDataKey ;;
*"s3api head-object"*)
	allowed head-object && { echo '{"ContentLength": 1}'; exit 0; }
	echo "An error occurred (403) when calling the HeadObject operation: Forbidden" >&2; exit 254 ;;
*"secretsmanager list-secrets"*) denied ListSecrets secretsmanager:ListSecrets ;;
*"sts assume-role"*) denied AssumeRole sts:AssumeRole ;;
*) echo "fake aws: unexpected $*" >&2; exit 2 ;;
esac
`,
	"kubectl": `#!/bin/sh
[ -z "${KUBECONFIG:-}" ] || { echo "fake kubectl: KUBECONFIG leaked in from the environment" >&2; exit 99; }
case "$*" in
*"get namespaces"*) printf 'namespace/default\nnamespace/kube-system\n' ;;
*"get secrets"*) echo 'Error from server (Forbidden): secrets is forbidden: User "devbox" cannot list resource "secrets"' >&2; exit 1 ;;
*) echo "fake kubectl: unexpected $*" >&2; exit 2 ;;
esac
`,
	"curl": `#!/bin/sh
case "$*" in
*internalappsproxy-service-live*/resources/datadog/*) printf 'HTTP 200' ;;
*internalapps.column.com*) echo "curl: (22) The requested URL returned error: 403" >&2; exit 22 ;;
*) echo "fake curl: unexpected $*" >&2; exit 2 ;;
esac
`,
	"mysql": `#!/bin/sh
case "$*" in
*internalappsproxy-db-live*|*internalappsproxy-internalappsdb-live*) echo "$(id -un)@%" ;;
*) echo "fake mysql: unexpected $*" >&2; exit 2 ;;
esac
`,
}

func fakeToolDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for name, script := range fakeTools {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestDoctorAccess runs `hopper doctor --access` with the shipped access
// checks against fake tools: it passes on a box with the right access and
// fails loudly, without showing what it read, when a call that must be denied
// goes through.
func TestDoctorAccess(t *testing.T) {
	parallel(t)
	tools := fakeToolDir(t)
	config, err := filepath.Abs(filepath.Join("..", "..", "deploy", "devbox", "access.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	run := func(env ...string) (string, string, error) {
		cmd := exec.Command(hopperBin, "doctor", "--access", "--access-config", config)
		cmd.Env = append(scrubbedEnv(), "PATH="+tools+":/usr/bin:/bin", "HOME="+t.TempDir(), "KUBECONFIG=/elsewhere",
			"AWS_PROFILE=admin", "AWS_SESSION_TOKEN=x", "AWS_ROLE_ARN=arn:aws:iam::1:role/admin", "AWS_WEB_IDENTITY_TOKEN_FILE=/t",
			"AWS_CONTAINER_CREDENTIALS_FULL_URI=http://169.254.170.23/creds", "AWS_EC2_METADATA_DISABLED=true", "AWS_REGION=us-west-2")
		cmd.Env = append(cmd.Env, env...)
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		err := cmd.Run()
		return stdout.String(), stderr.String(), err
	}

	stdout, stderr, err := run()
	if err != nil {
		t.Fatalf("on a box with the right access: %v\n%s%s", err, stdout, stderr)
	}
	for _, want := range []string{
		"ok  aws staging",
		"ok  aws data-infra-prod",
		"ok  kube eks-fld1",
		"ok  read: datadog log search through internalappsproxy",
		"ok  read: internal_apps_db read through internalappsproxy",
		"ok  must fail: secret value in prod",
		"ok  must fail: terraform state object",
		"ok  must fail: internalapps.column.com app page from the box",
	} {
		if !strings.Contains(stdout, want) {
			t.Errorf("output lacks %q:\n%s", want, stdout)
		}
	}
	if strings.Contains(stdout, "FAIL") || strings.Contains(stderr, "!!!") {
		t.Errorf("a failure on a box with the right access:\n%s%s", stdout, stderr)
	}

	stdout, stderr, err = run("FAKE_ALLOW=get-secret-value head-object")
	if err == nil {
		t.Fatalf("passed with secret values and state readable:\n%s", stdout)
	}
	if strings.Contains(stdout+stderr, "hunter2") || strings.Contains(stdout+stderr, "ContentLength") {
		t.Errorf("the doctor showed what a denied call read:\n%s%s", stdout, stderr)
	}
	for _, want := range []string{
		"!!! 3 call(s) the box must be denied got past the policy",
		"!!!   must fail: secret value in staging",
		"!!!   must fail: terraform state object",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if !strings.Contains(stdout, "FAIL  must fail: secret value in prod") {
		t.Errorf("stdout:\n%s", stdout)
	}
}

// TestInstallWritesTheBoxConfigs runs deploy/install.sh in a scratch home with
// fake systemd, tmux and hopper, and checks the configs it installs.
func TestInstallWritesTheBoxConfigs(t *testing.T) {
	parallel(t)
	src := t.TempDir()
	repo := filepath.Join("..", "..", "deploy")
	for _, f := range []string{"install.sh", "hopper.service", "devbox/agent-instructions.md", "devbox/aws-config", "devbox/kubeconfig", "devbox/access.yaml"} {
		data, err := os.ReadFile(filepath.Join(repo, f))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(src, filepath.Base(f)), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	fakes := t.TempDir()
	for name, script := range map[string]string{
		"loginctl":   "#!/bin/sh\necho yes\n",
		"systemctl":  "#!/bin/sh\ncase \"$*\" in *is-active*) echo active ;; *MainPID*) echo 4242 ;; esac\nexit 0\n",
		"journalctl": "#!/bin/sh\nexit 0\n",
		"flock":      "#!/bin/sh\nexit 0\n",
		"pkill":      "#!/bin/sh\nexit 1\n",
		"pgrep":      "#!/bin/sh\nexit 1\n",
		"tmux":       "#!/bin/sh\nexit 1\n",
	} {
		if err := os.WriteFile(filepath.Join(fakes, name), []byte(script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(src, "hopper"), []byte("#!/bin/sh\n[ \"$1\" = doctor ] && echo \"ok  daemon      fake\"\necho fake-hopper\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	mine := "[profile mine]\nregion = eu-west-1\n"
	if err := os.WriteFile(filepath.Join(home, ".aws", "config"), []byte(mine), 0o600); err != nil {
		t.Fatal(err)
	}
	install := func() {
		t.Helper()
		cmd := exec.Command("sh", filepath.Join(src, "install.sh"), "ben@example.com")
		cmd.Env = append(scrubbedEnv(), "HOME="+home, "USER=ben", "PATH="+fakes+":/usr/bin:/bin")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("install.sh: %v\n%s", err, out)
		}
	}
	install()
	install()

	read := func(path string) string {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(home, path))
		if err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(filepath.Join(home, path))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 && !strings.HasSuffix(path, ".before-hopper") {
			t.Errorf("%s is %v, want 0600", path, info.Mode().Perm())
		}
		return string(data)
	}
	aws := read(".aws/config")
	if !strings.Contains(aws, "role_arn = arn:aws:iam::420108642720:role/devbox-readonly-ben\n") || strings.Contains(aws, "DEVBOX_OWNER") {
		t.Errorf("~/.aws/config:\n%s", aws)
	}
	if got := read(".aws/config.before-hopper"); got != mine {
		t.Errorf("the old ~/.aws/config was not kept: %q", got)
	}
	if kube := read(".kube/config"); !strings.Contains(kube, "server: https://eks-staging.tail3d4e4.ts.net") {
		t.Errorf("~/.kube/config:\n%s", kube)
	}
	if access := read(".config/hopper/access.yaml"); !strings.Contains(access, "must_fail:") {
		t.Errorf("access.yaml:\n%s", access)
	}

	// A build that cannot read the config is refused before it replaces the
	// installed one, so the running daemon keeps going.
	refusing := "#!/bin/sh\n[ \"$2\" = --check-config ] && { echo 'line 1: unknown key repos' >&2; exit 1; }\necho new-hopper\n"
	if err := os.WriteFile(filepath.Join(src, "hopper"), []byte(refusing), 0o755); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("sh", filepath.Join(src, "install.sh"), "ben@example.com")
	cmd.Env = append(scrubbedEnv(), "HOME="+home, "USER=ben", "PATH="+fakes+":/usr/bin:/bin")
	out, err := cmd.CombinedOutput()
	if err == nil || !strings.Contains(string(out), "cannot read the config") || !strings.Contains(string(out), "unknown key repos") {
		t.Errorf("install.sh with a build that cannot read the config: %v\n%s", err, out)
	}
	if installed, _ := os.ReadFile(filepath.Join(home, ".local", "bin", "hopper")); strings.Contains(string(installed), "new-hopper") {
		t.Error("the refused build replaced the installed one")
	}
}
