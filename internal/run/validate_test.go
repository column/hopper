package run

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/column/hopper/internal/validate"
)

const designExample = `site: bastion                    # laptop | bastion | pci | proxy
reason: Roll the staging nodegroup to the patched AMI
evidence: Nodegroup is on ami-0abc; two nodes cordoned; PDBs allow one at a time
steps:
  - tool: kubectl                # aws | kubectl | helm | terraform | columnctl | gh | http | script
    target: {context: eks-staging, namespace: karpenter}
    args: [create, pdb, tmp-roll, --selector, app=api, --max-unavailable, "1"]
  - tool: aws
    target: {profile: staging, region: us-west-2}
    args: [eks, update-nodegroup-version, --cluster-name, staging, --nodegroup-name, core]
    capture: {update_id: .update.id}     # usable in later steps as {{update_id}}
`

func TestParseAndComposeTheDesignExample(t *testing.T) {
	r, err := Parse([]byte(designExample))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	cmds, err := r.Compose()
	if err != nil {
		t.Fatalf("compose: %v", err)
	}
	want := [][]string{
		{"kubectl", "--context", "eks-staging", "-n", "karpenter", "create", "pdb", "tmp-roll", "--selector", "app=api", "--max-unavailable", "1"},
		{"aws", "--profile", "staging", "--region", "us-west-2", "eks", "update-nodegroup-version", "--cluster-name", "staging", "--nodegroup-name", "core"},
	}
	if len(cmds) != len(want) {
		t.Fatalf("%d commands, want %d", len(cmds), len(want))
	}
	for i := range want {
		if !slices.Equal(cmds[i].Argv, want[i]) {
			t.Errorf("step %d\n got %s\nwant %s", i+1, FormatArgv(cmds[i].Argv), FormatArgv(want[i]))
		}
	}
	if r.Steps[1].Capture["update_id"] != ".update.id" {
		t.Errorf("capture = %v", r.Steps[1].Capture)
	}
}

func TestParseKeepsArgumentsAsWritten(t *testing.T) {
	r, err := Parse([]byte(`site: laptop
reason: r
evidence: e
steps:
  - tool: kubectl
    target: {context: eks-prod}
    args:
      - scale
      - deploy/api
      - --replicas
      - 1
      - yes
      - ~
      - 0x10
      - 1.50
      - "quoted: “curly” ‘single’"
      - 'it''s'
      - |
        line one
        line two
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	want := Args{"scale", "deploy/api", "--replicas", "1", "yes", "~", "0x10", "1.50", "quoted: “curly” ‘single’", "it's", "line one\nline two\n"}
	if got := r.Steps[0].Args; !slices.Equal(got, want) {
		t.Errorf("args\n got %s\nwant %s", FormatArgv(got), FormatArgv(want))
	}
}

func TestParseAllowsCommentsThatCutNothing(t *testing.T) {
	r, err := Parse([]byte(`site: laptop  # where it runs
# chat #9, #28
reason: "Three commands (chat #9, #28)"  # from RUNS.md
evidence: 'seen in log #4123'
steps:
  - tool: aws  # read only
    target: {profile: staging, region: us-west-2}
    args: [eks, list-clusters]
`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if r.Reason != "Three commands (chat #9, #28)" || r.Evidence != "seen in log #4123" {
		t.Errorf("reason %q, evidence %q", r.Reason, r.Evidence)
	}
}

func TestParseRefuses(t *testing.T) {
	tests := []struct {
		name string
		yaml string
		want string
	}{
		{"an empty file", "", "the run file is empty"},
		{"a misspelt field", "site: laptop\nresaon: r\n", "field resaon not found"},
		{"a misspelt step field", "site: laptop\nsteps:\n  - tool: aws\n    tagret: {profile: p}\n", "field tagret not found"},
		{"a misspelt target field", "steps:\n  - target: {contxt: eks-prod}\n", "field contxt not found"},
		{"two documents", "site: laptop\n---\nsite: bastion\n", "one YAML document"},
		{"args as a string", "steps:\n  - args: get pods\n", "args must be a list of strings"},
		{"a nested list in args", "steps:\n  - args: [get, [pods]]\n", "each argument must be a single string"},
		{"a map in args", "steps:\n  - args: [get, {a: b}]\n", "each argument must be a single string"},
		{"an alias in args", "steps:\n  - args: [&a get, *a]\n", "each argument must be a single string"},
		{"not YAML", "site: [laptop\n", "read run file"},
		{"a comment cutting the reason", "site: laptop\nreason: Three commands (chat #9, #28)\n", `line 2: reason stops at "Three commands (chat"`},
		{"a comment cutting the evidence", "evidence: seen in log #4123\n", `evidence stops at "seen in log"`},
		{"a comment cutting the expected result", "expected: CPU limit is 1200 # after patch\n", `expected stops at "CPU limit is 1200"`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Parse([]byte(tt.yaml))
			if err == nil {
				t.Fatal("parsed; want an error")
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

func validRequest() Request {
	return Request{
		Site:     SiteLaptop,
		Reason:   "List the staging clusters",
		Evidence: "Read only",
		Steps:    []Step{{Tool: ToolAWS, Target: staging, Args: Args{"eks", "list-clusters"}}},
	}
}

func TestValidateNamesTheLimit(t *testing.T) {
	step := validRequest().Steps[0]
	tests := []struct {
		name   string
		change func(*Request)
		want   string
	}{
		{"no site", func(r *Request) { r.Site = "" }, "site is required"},
		{"an unknown site", func(r *Request) { r.Site = "prod" }, `site "prod" does not exist`},
		{"no reason", func(r *Request) { r.Reason = " " }, "reason is required"},
		{"a long reason", func(r *Request) { r.Reason = strings.Repeat("é", ReasonLimit+1) }, "reason is 301 characters; the limit is 300"},
		{"no evidence", func(r *Request) { r.Evidence = "" }, "evidence is required"},
		{"long evidence", func(r *Request) { r.Evidence = strings.Repeat("x", EvidenceLimit+1) }, "evidence is 601 characters; the limit is 600"},
		{"a long expected result", func(r *Request) { r.Expected = strings.Repeat("x", ExpectedLimit+1) }, "expected is 161 characters; the limit is 160"},
		{"an escape sequence in the reason", func(r *Request) { r.Reason = "ok\x1b[2Jfake" }, "reason contains a control character"},
		{"a carriage return in the evidence", func(r *Request) { r.Evidence = "a\rb" }, "evidence contains a control character"},
		{"no steps", func(r *Request) { r.Steps = nil }, "a run needs at least 1 step"},
		{"too many steps", func(r *Request) { r.Steps = slices.Repeat([]Step{step}, MaxSteps+1) }, "11 steps; the limit is 10"},
		{"a bad second step", func(r *Request) {
			r.Steps = append(r.Steps, Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"get", "pods", "--context=eks-prod"}})
		}, `step 2: argument 3 "--context=eks-prod" sets --context`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := validRequest()
			tt.change(&r)
			err := r.Validate()
			if err == nil {
				t.Fatal("valid; want an error")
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

func TestValidateAcceptsTheLimits(t *testing.T) {
	r := validRequest()
	r.Reason = strings.Repeat("é", ReasonLimit)
	r.Evidence = strings.Repeat("x", EvidenceLimit)
	r.Expected = strings.Repeat("x", ExpectedLimit)
	r.Evidence = "line one\n\tline two"
	r.Steps = slices.Repeat(r.Steps, MaxSteps)
	if err := r.Validate(); err != nil {
		t.Errorf("validate: %v", err)
	}
}

func TestValidateCaptures(t *testing.T) {
	update := Step{Tool: ToolAWS, Target: staging, Args: Args{"eks", "update-nodegroup-version"}, Capture: map[string]string{"update_id": ".update.id"}}
	describe := Step{Tool: ToolAWS, Target: staging, Args: Args{"eks", "describe-update", "--update-id", "{{update_id}}"}}
	template := Step{Tool: ToolKubectl, Target: eksProd, Args: Args{"get", "pods", "-o", "go-template={{.metadata.name}}"}}
	tests := []struct {
		name  string
		steps []Step
		want  string
	}{
		{"a capture used by a later step", []Step{update, describe, template}, ""},
		{"a capture used before it is made", []Step{describe, update}, "step 1: argument 4 \"{{update_id}}\" uses {{update_id}}, which no earlier step captures"},
		{"a capture used by its own step", []Step{{Tool: ToolAWS, Target: staging, Args: Args{"eks", "x", "{{a}}"}, Capture: map[string]string{"a": ".a"}}}, "uses {{a}}"},
		{"a capture name with capitals", []Step{{Tool: ToolAWS, Target: staging, Args: Args{"eks", "x"}, Capture: map[string]string{"UpdateID": ".a"}}}, `capture name "UpdateID"`},
		{"a capture path without a dot", []Step{{Tool: ToolAWS, Target: staging, Args: Args{"eks", "x"}, Capture: map[string]string{"a": "update.id"}}}, "must start with a dot"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := validRequest()
			r.Steps = tt.steps
			err := r.Validate()
			if tt.want == "" {
				if err != nil {
					t.Errorf("validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v\nwant it to contain %q", err, tt.want)
			}
		})
	}
}
