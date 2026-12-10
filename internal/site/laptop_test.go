package site

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
)

func TestLaptopExecRunsTheArgumentListWithNoShell(t *testing.T) {
	var stdout bytes.Buffer
	got, err := NewLaptop(nil).Exec(context.Background(), run.Command{Argv: []string{"/bin/echo", "$HOME; `id`"}}, run.Output{Stdout: &stdout, Stderr: &stdout})
	if err != nil || got.ExitCode != 0 {
		t.Fatalf("Exec = %+v, %v", got, err)
	}
	if stdout.String() != "$HOME; `id`\n" {
		t.Errorf("stdout = %q, want the argument as it was", stdout.String())
	}
}

func TestLaptopExecReportsTheExitCode(t *testing.T) {
	var out bytes.Buffer
	got, err := NewLaptop(nil).Exec(context.Background(), run.Command{Argv: []string{"/usr/bin/false"}}, run.Output{Stdout: &out, Stderr: &out})
	if err != nil || got.ExitCode != 1 {
		t.Errorf("Exec = %+v, %v; want exit 1 and no error", got, err)
	}
	if _, err := NewLaptop(nil).Exec(context.Background(), run.Command{Argv: []string{"/no/such/tool"}}, run.Output{Stdout: &out, Stderr: &out}); err == nil {
		t.Error("a missing tool ran")
	}
}

func TestLaptopRunsAScriptBesideItsFilesInANewDirectory(t *testing.T) {
	files := map[string][]byte{"check.sh": []byte("pwd\nls\ncat ids.txt\n"), "ids.txt": []byte("a\nb\n")}
	var stdout, stderr bytes.Buffer
	cmd := run.Command{Tool: run.ToolScript, Argv: []string{"bash", "check.sh"}, Files: files}
	got, err := NewLaptop(nil).Exec(context.Background(), cmd, run.Output{Stdout: &stdout, Stderr: &stderr})
	if err != nil || got.ExitCode != 0 {
		t.Fatalf("Exec = %+v, %v; stderr %q", got, err, stderr.String())
	}
	dir, rest, _ := strings.Cut(stdout.String(), "\n")
	if rest != "check.sh\nids.txt\na\nb\n" {
		t.Errorf("stdout = %q; want the files beside the script", stdout.String())
	}
	if !strings.Contains(filepath.Base(dir), "hopper-script-") {
		t.Errorf("ran in %s; want a new directory", dir)
	}
	if _, err := os.Stat(dir); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the script's directory is left behind: %v", err)
	}
}

func TestLaptopExecStopsWhenCancelled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	var out bytes.Buffer
	start := time.Now()
	_, err := NewLaptop(nil).Exec(ctx, run.Command{Argv: []string{"/bin/sleep", "30"}}, run.Output{Stdout: &out, Stderr: &out})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 10*time.Second {
		t.Errorf("err = %v after %s; want it stopped by the deadline", err, time.Since(start))
	}
}

const awsConfig = `
[profile staging]
sso_account_id = 111111111111
sso_role_name = ReadOnly

[profile pci-prod]
sso_account_id = 767828725818
sso_role_name = AWSAdministratorAccess
`

const kubeconfig = `
clusters:
  - name: eks-staging
    cluster: {server: "https://eks-staging.tail3d4e4.ts.net"}
  - name: eks-pci-prod-west
    cluster: {server: "https://eks-pci-prod-west.tail95b85b.ts.net"}
contexts:
  - name: eks-staging
    context: {cluster: eks-staging}
  - name: eks-pci-prod-west
    context: {cluster: eks-pci-prod-west}
`

func withConfigs(t *testing.T, l *Laptop) *Laptop {
	t.Helper()
	aws, err := run.ParseAWSConfig("config", []byte(awsConfig))
	if err != nil {
		t.Fatal(err)
	}
	var kube run.KubeConfig
	if err := kube.AddKubeconfig("kubeconfig", []byte(kubeconfig)); err != nil {
		t.Fatal(err)
	}
	l.loadResolver = func() (run.Resolver, error) { return run.Resolver{AWS: aws, Kube: kube}, nil }
	return l
}

func awsStep(profile string) run.Step {
	return run.Step{Tool: run.ToolAWS, Target: run.Target{Profile: profile, Region: "us-west-2"}}
}

func kubectlStep(context string) run.Step {
	return run.Step{Tool: run.ToolKubectl, Target: run.Target{Context: context}}
}

func TestPCIResolvesOnlyThePCIAccountAndClusters(t *testing.T) {
	pci := withConfigs(t, NewPCI(nil))
	got, err := pci.Resolve(context.Background(), awsStep("pci-prod"), run.Command{})
	if err != nil || got.AccountID != pciAccount || got.Role != "AWSAdministratorAccess" {
		t.Errorf("pci-prod = %+v, %v", got, err)
	}
	got, err = pci.Resolve(context.Background(), kubectlStep("eks-pci-prod-west"), run.Command{})
	if err != nil || got.Server != "https://eks-pci-prod-west.tail95b85b.ts.net" {
		t.Errorf("eks-pci-prod-west = %+v, %v", got, err)
	}
	if _, err := pci.Resolve(context.Background(), awsStep("staging"), run.Command{}); err == nil || !strings.Contains(err.Error(), "not the PCI account 767828725818; use site: laptop") {
		t.Errorf("staging on pci: %v", err)
	}
	if _, err := pci.Resolve(context.Background(), kubectlStep("eks-staging"), run.Command{}); err == nil || !strings.Contains(err.Error(), "is not on the PCI tailnet; use site: laptop") {
		t.Errorf("eks-staging on pci: %v", err)
	}
}

func TestPCIResolveRefusesNeverRows(t *testing.T) {
	pci := withConfigs(t, NewPCI(nil))
	step := kubectlStep("eks-pci-prod-west")
	step.Args = run.Args{"get", "secrets"}
	if _, err := pci.Resolve(context.Background(), step, run.Command{}); err == nil || !strings.Contains(err.Error(), "never table row B6") {
		t.Errorf("get secrets on pci: %v", err)
	}
	step.Args = run.Args{"get", "pods"}
	if _, err := pci.Resolve(context.Background(), step, run.Command{}); err != nil {
		t.Errorf("get pods on pci: %v", err)
	}
	laptop := withConfigs(t, NewLaptop(nil))
	staging := kubectlStep("eks-staging")
	staging.Args = run.Args{"get", "secrets"}
	if _, err := laptop.Resolve(context.Background(), staging, run.Command{}); err != nil {
		t.Errorf("get secrets on the laptop: %v", err)
	}
}

func TestLaptopResolvesAScriptWithoutReadingItsConfigs(t *testing.T) {
	laptop := NewLaptop(nil)
	laptop.loadResolver = func() (run.Resolver, error) {
		return run.Resolver{}, errors.New("kubeconfig: yaml: line 3: bad indentation")
	}
	got, err := laptop.Resolve(context.Background(), run.Step{Tool: run.ToolScript, File: "check.sh"}, run.Command{})
	if err != nil || got != (run.Resolved{}) {
		t.Errorf("script = %+v, %v; want it resolved with nothing to read", got, err)
	}
	if _, err := laptop.Resolve(context.Background(), awsStep("staging"), run.Command{}); err == nil {
		t.Error("an aws step resolved with an unreadable config")
	}
}

func TestLaptopRefusesPCITargets(t *testing.T) {
	laptop := withConfigs(t, NewLaptop(nil))
	if _, err := laptop.Resolve(context.Background(), awsStep("staging"), run.Command{}); err != nil {
		t.Errorf("staging: %v", err)
	}
	if _, err := laptop.Resolve(context.Background(), awsStep("pci-prod"), run.Command{}); err == nil || !strings.Contains(err.Error(), "is in the PCI account 767828725818; use site: pci") {
		t.Errorf("pci-prod on laptop: %v", err)
	}
	if _, err := laptop.Resolve(context.Background(), kubectlStep("eks-pci-prod-west"), run.Command{}); err == nil || !strings.Contains(err.Error(), "is on the PCI tailnet; use site: pci") {
		t.Errorf("eks-pci-prod-west on laptop: %v", err)
	}
}

type fixedTailnet struct {
	status tailnet.Status
	err    error
}

func (f fixedTailnet) Current(context.Context) (tailnet.Status, error) { return f.status, f.err }

func TestReadyReportsTheTailnetNeededAndTheCurrentOne(t *testing.T) {
	onMain := fixedTailnet{status: tailnet.Status{Tailnet: tailnet.Main, State: "Running"}}
	st, err := NewLaptop(onMain).Ready(context.Background())
	if err != nil || !st.Ready || st.Tailnet != tailnet.Main || st.Current != tailnet.Main {
		t.Errorf("laptop on main = %+v, %v", st, err)
	}
	st, err = NewPCI(onMain).Ready(context.Background())
	if err != nil || st.Ready || st.Tailnet != tailnet.PCI || st.Current != tailnet.Main || !st.OnlyWrongTailnet() {
		t.Errorf("pci on main = %+v, %v", st, err)
	}
	if st.Detail != "the laptop is on column.com; pci needs _column_pci" {
		t.Errorf("detail = %q", st.Detail)
	}
	stopped := fixedTailnet{status: tailnet.Status{Tailnet: tailnet.Main, State: "Stopped"}}
	if st, _ := NewLaptop(stopped).Ready(context.Background()); st.Ready || st.OnlyWrongTailnet() || st.Detail != "Tailscale is Stopped" {
		t.Errorf("laptop with Tailscale stopped = %+v", st)
	}
	unreadable := fixedTailnet{err: errors.New("tailscale: not installed")}
	if st, _ := NewPCI(unreadable).Ready(context.Background()); st.Ready || st.OnlyWrongTailnet() {
		t.Errorf("pci with no tailscale = %+v", st)
	}
}
