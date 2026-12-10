package run

import (
	"errors"
	"strings"
	"testing"

	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/validate"
)

var (
	pciAWS  = Target{Profile: "pci-prod", Region: "us-west-2"}
	pciKube = Target{Context: "eks-pci-prod-west", Namespace: "app"}
)

func pciRun(steps ...Step) Request {
	return Request{Site: SitePCI, Reason: "r", Evidence: "e", Steps: steps}
}

func TestComposeRefusesNeverRowsOnPCI(t *testing.T) {
	for _, s := range []Step{
		{Tool: ToolAWS, Target: pciAWS, Args: Args{"secretsmanager", "get-secret-value", "--secret-id", "x"}},
		{Tool: ToolKubectl, Target: pciKube, Args: Args{"get", "secret/x", "-o", "yaml"}},
		{Tool: ToolKubectl, Target: pciKube, Args: Args{"exec", "api-1", "--", "sh"}},
		{Tool: ToolKubectl, Target: pciKube, Args: Args{"logs", "api-1"}},
		{Tool: ToolKubectl, Target: Target{Context: "eks-pci-prod-west"}, Args: Args{"logs", "-A", "-l", "app=x"}},
	} {
		r := pciRun(s)
		_, err := r.Compose()
		if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "never table row") {
			t.Errorf("%q: err = %v, want a never-table refusal", s.Args, err)
		}
	}
}

func TestComposeAllowsNeverRowsOffPCI(t *testing.T) {
	r := Request{Site: SiteLaptop, Reason: "r", Evidence: "e", Steps: []Step{
		{Tool: ToolKubectl, Target: pciKube, Args: Args{"get", "secrets"}},
	}}
	if _, err := r.Compose(); err != nil {
		t.Fatalf("laptop get secrets: %v", err)
	}
}

func TestComposeKeepsAskAndAllowRowsOnPCI(t *testing.T) {
	r := pciRun(
		Step{Tool: ToolAWS, Target: pciAWS, Args: Args{"sts", "get-caller-identity"}},
		Step{Tool: ToolAWS, Target: pciAWS, Args: Args{"guardduty", "list-findings", "--detector-id", "d"}},
		Step{Tool: ToolKubectl, Target: pciKube, Args: Args{"get", "configmaps"}},
		Step{Tool: ToolKubectl, Target: Target{Context: "eks-pci-prod-west", Namespace: "kube-system"}, Args: Args{"logs", "coredns-1"}},
	)
	cmds, err := r.Compose()
	if err != nil {
		t.Fatal(err)
	}
	want := []pci.Class{pci.Allow, pci.Ask, pci.Ask, pci.Allow}
	for i, cmd := range cmds {
		if got := r.Steps[i].Classify(cmd).Class; got != want[i] {
			t.Errorf("step %d class = %s, want %s", i+1, got, want[i])
		}
	}
}

func TestComposeStepRefusesACapturedNeverValueOnPCI(t *testing.T) {
	r := pciRun(
		Step{Tool: ToolAWS, Target: pciAWS, Args: Args{"eks", "list-clusters"}, Capture: map[string]string{"kind": ".clusters[0]"}},
		Step{Tool: ToolKubectl, Target: pciKube, Args: Args{"get", "{{kind}}"}},
	)
	if _, err := r.Compose(); err != nil {
		t.Fatalf("compose with a capture: %v", err)
	}
	if _, err := r.ComposeStep(1, map[string]string{"kind": "pods"}); err != nil {
		t.Fatalf("captured pods: %v", err)
	}
	_, err := r.ComposeStep(1, map[string]string{"kind": "secrets"})
	if !errors.Is(err, validate.ErrInvalid) || !strings.Contains(err.Error(), "B6") {
		t.Errorf("captured secrets: err = %v, want a B6 refusal", err)
	}
}

func TestComposeRefusesTargetBypassesOnPCI(t *testing.T) {
	infra := Target{Context: "eks-pci-prod-west", Namespace: "kube-system"}
	for _, args := range []Args{
		{"logs", "--namespace=cards", "api-1"},
		{"logs", "-n", "cards", "api-1"},
		{"logs", "-ncards", "api-1"},
		{"logs", "api-1", "--", "-n", "cards"},
		{"get", "pods", "--kubeconfig=/tmp/k"},
		{"--kubeconfig=/tmp/k", "get", "secret"},
		{"KUBECONFIG=/tmp/k", "get", "pods"},
		{"get", "pods", "--context=eks-prod"},
		{"get", "pods", "--server=https://x"},
		{"get", "secrets", "--", "x"},
		{"logs", "-A", "-l", "app=x"},
		{"get", "-Af", "https://example.com/object.yaml", "-o", "yaml"},
	} {
		r := pciRun(Step{Tool: ToolKubectl, Target: infra, Args: args})
		if _, err := r.Compose(); !errors.Is(err, validate.ErrInvalid) {
			t.Errorf("%q: err = %v, want refused", args, err)
		}
	}
}
