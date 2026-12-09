package run

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"slices"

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
)

type Request struct {
	Site     Site   `json:"site" yaml:"site"`
	Reason   string `json:"reason" yaml:"reason"`
	Evidence string `json:"evidence" yaml:"evidence"`
	Expected string `json:"expected,omitempty" yaml:"expected"`
	Steps    []Step `json:"steps" yaml:"steps"`
}

type Step struct {
	Tool    Tool              `json:"tool" yaml:"tool"`
	Target  Target            `json:"target" yaml:"target"`
	Args    Args              `json:"args" yaml:"args"`
	Capture map[string]string `json:"capture,omitempty" yaml:"capture"`
}

type Target struct {
	Profile   string `json:"profile,omitempty" yaml:"profile"`
	Region    string `json:"region,omitempty" yaml:"region"`
	Context   string `json:"context,omitempty" yaml:"context"`
	Namespace string `json:"namespace,omitempty" yaml:"namespace"`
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

var textFields = []string{"reason", "evidence", "expected"}

// refuseCutText catches an unquoted " #" in a text field, which YAML reads as
// the start of a comment, so the card would show the text cut short.
func refuseCutText(data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return validate.Errorf("read run file: %s", err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	fields := doc.Content[0].Content
	for i := 0; i+1 < len(fields); i += 2 {
		key, value := fields[i], fields[i+1]
		if !slices.Contains(textFields, key.Value) {
			continue
		}
		if value.Style == 0 && value.LineComment != "" {
			return validate.Errorf(
				"line %d: %s stops at %q because YAML reads \" #\" as a comment; quote the whole value, or put the comment on its own line",
				value.Line, key.Value, value.Value,
			)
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
