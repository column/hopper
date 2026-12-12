package run

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"go.yaml.in/yaml/v3"

	"github.com/column/hopper/internal/validate"
)

type Site string

const (
	SiteLaptop  Site = "laptop"
	SiteBastion Site = "bastion"
	SitePCI     Site = "pci"
	SiteProxy   Site = "proxy"
)

type Tool string

const (
	ToolAWS     Tool = "aws"
	ToolKubectl Tool = "kubectl"
	ToolScript  Tool = "script"
	ToolHTTP    Tool = "http"
	// ToolGH and ToolDepot only rerun CI, and only on the laptop.
	ToolGH    Tool = "gh"
	ToolDepot Tool = "depot"
	// ToolTerraform plans or applies one root of column/column on the
	// bastion, at a pushed commit.
	ToolTerraform Tool = "terraform"
)

// Grantable is whether a grant can ever cover this step. A script is shown
// in full and approved every time. So is every terraform step: a plan runs
// the commit's providers and data sources with the bastion's admin roles.
func (s Step) Grantable() bool { return s.Tool != ToolScript && s.Tool != ToolTerraform }

type Request struct {
	Site Site `json:"site" yaml:"site"`
	// Summary is what the run does and why, in a few lines; it heads the card.
	Summary string `json:"summary" yaml:"summary"`
	// Reason is the summary of a run raised before runs had one. It is read,
	// never written: a run file cannot set it.
	Reason string `json:"reason,omitempty" yaml:"-"`
	// Files are attached for script steps. In a run file each is a path,
	// relative to the file; ReadFile reads them in.
	Files []Attachment `json:"files,omitempty" yaml:"files"`
	Steps []Step       `json:"steps" yaml:"steps"`
}

type Step struct {
	// Title says what the step does, in a few words, over its command.
	Title   string            `json:"title,omitempty" yaml:"title"`
	Tool    Tool              `json:"tool" yaml:"tool"`
	Target  Target            `json:"target" yaml:"target"`
	Args    Args              `json:"args" yaml:"args"`
	Capture map[string]string `json:"capture,omitempty" yaml:"capture"`
	// File is the attached file a script step runs with bash.
	File string `json:"file,omitempty" yaml:"file"`
	// Method, Resource, Path and Body are an http step's call to
	// internalappsproxy.
	Method   string `json:"method,omitempty" yaml:"method"`
	Resource string `json:"resource,omitempty" yaml:"resource"`
	Path     string `json:"path,omitempty" yaml:"path"`
	Body     Body   `json:"body,omitempty" yaml:"body"`
	// Plan is the saved plan a terraform apply step applies. The daemon
	// fills it in when the run is raised; a run file cannot set it.
	Plan *PlanRef `json:"plan,omitempty" yaml:"-"`
}

type Target struct {
	Profile   string `json:"profile,omitempty" yaml:"profile"`
	Region    string `json:"region,omitempty" yaml:"region"`
	Context   string `json:"context,omitempty" yaml:"context"`
	Namespace string `json:"namespace,omitempty" yaml:"namespace"`
	// Repo is gh's GitHub repo, as owner/name.
	Repo string `json:"repo,omitempty" yaml:"repo"`
	// Org is depot's organization ID.
	Org string `json:"org,omitempty" yaml:"org"`
	// Ref is the pushed commit a terraform step plans or applies, and Root
	// the directory in the repo it runs in.
	Ref  string `json:"ref,omitempty" yaml:"ref"`
	Root string `json:"root,omitempty" yaml:"root"`
}

type Args []string

// UnmarshalYAML keeps each argument as the text the agent wrote, so 1, yes
// and ~ stay the strings "1", "yes" and "~" instead of being retyped.
func (a *Args) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.SequenceNode {
		return validate.Errorf("line %d: args must be a list of strings", node.Line)
	}
	args := make(Args, 0, len(node.Content))
	for _, item := range node.Content {
		if item.Kind != yaml.ScalarNode {
			return validate.Errorf("line %d: each argument must be a single string, not a list, map or alias", item.Line)
		}
		args = append(args, item.Value)
	}
	*a = args
	return nil
}

// Parse reads a run file. Unknown fields and extra documents are errors, so a
// misspelt field is never silently dropped.
func Parse(data []byte) (*Request, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var r Request
	if err := dec.Decode(&r); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, validate.Errorf("the run file is empty")
		}
		var invalid *validate.Error
		if errors.As(err, &invalid) {
			return nil, err
		}
		return nil, validate.Errorf("read run file: %s", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, validate.Errorf("the run file must hold one YAML document")
	}
	if err := refuseCutText(data); err != nil {
		return nil, err
	}
	return &r, nil
}

// refuseCutText catches an unquoted " #" in the summary or a step's title,
// which YAML reads as the start of a comment, so the card would show the
// text cut short.
func refuseCutText(data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return validate.Errorf("read run file: %s", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	root := doc.Content[0]
	if err := checkCut(root, "summary"); err != nil {
		return err
	}
	steps := mappingValue(root, "steps")
	if steps == nil || steps.Kind != yaml.SequenceNode {
		return nil
	}
	for _, step := range steps.Content {
		if err := checkCut(step, "title"); err != nil {
			return err
		}
	}
	return nil
}

func checkCut(node *yaml.Node, field string) error {
	value := mappingValue(node, field)
	if value == nil || value.Style != 0 || value.LineComment == "" {
		return nil
	}
	return validate.Errorf(
		"line %d: %s stops at %q because YAML reads \" #\" as a comment; quote the whole value, or put the comment on its own line",
		value.Line, field, value.Value,
	)
}

func mappingValue(node *yaml.Node, key string) *yaml.Node {
	if node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}

func (s Site) valid() bool {
	switch s {
	case SiteLaptop, SiteBastion, SitePCI, SiteProxy:
		return true
	}
	return false
}

func stepError(i int, err error) error {
	return validate.Errorf("step %d: %s", i+1, err)
}

func argError(
	i int,
	arg, format string,
	a ...any,
) error {
	return validate.Errorf("argument %d %q %s", i+1, arg, fmt.Sprintf(format, a...))
}
