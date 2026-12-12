package main

import (
	"testing"

	"github.com/column/hopper/internal/run"
)

func TestADryRunNamesATerraformStepsRoot(t *testing.T) {
	target := run.Target{Repo: run.TerraformRepo, Ref: "2593a115865613eceb5f79d078e2762ee04c1b8d", Root: "terraform/ecr-prod"}
	got := describeTarget(target, run.Command{Tool: run.ToolTerraform})
	if want := "root terraform/ecr-prod of column/column at 2593a115865613eceb5f79d078e2762ee04c1b8d"; got != want {
		t.Errorf("describe = %q, want %q", got, want)
	}
}
