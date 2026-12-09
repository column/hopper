package run

import (
	"maps"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/column/hopper/internal/validate"
)

const (
	ReasonLimit   = 300
	EvidenceLimit = 600
	ExpectedLimit = 160
	MaxSteps      = 10
	MaxArgs       = 100
	ArgByteLimit  = 4096
	CaptureLimit  = 200
)

var (
	captureName = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	captureRef  = regexp.MustCompile(`\{\{([A-Za-z0-9_]+)\}\}`)
)

// Validate checks the limits and composes every step, so a run that passes
// is one the laptop can show and execute exactly.
func (r *Request) Validate() error {
	_, err := r.Compose()
	return err
}

// Compose validates the run and returns each step's command, in order.
func (r *Request) Compose() ([]Command, error) {
	if err := r.validateFields(); err != nil {
		return nil, err
	}
	captured := map[string]bool{}
	commands := make([]Command, 0, len(r.Steps))
	for i, s := range r.Steps {
		if err := s.validateCaptures(captured); err != nil {
			return nil, stepError(i, err)
		}
		cmd, err := s.compose(r.Site)
		if err != nil {
			return nil, stepError(i, err)
		}
		commands = append(commands, cmd)
		for name := range s.Capture {
			captured[name] = true
		}
	}
	return commands, nil
}

func (r *Request) validateFields() error {
	if r.Site == "" {
		return validate.Errorf("site is required: laptop, bastion, pci or proxy")
	}
	if !r.Site.valid() {
		return validate.Errorf("site %q does not exist; use laptop, bastion, pci or proxy", r.Site)
	}
	if err := validate.Text("reason", r.Reason, ReasonLimit); err != nil {
		return err
	}
	if err := validate.Text("evidence", r.Evidence, EvidenceLimit); err != nil {
		return err
	}
	if err := validate.OptionalText("expected", r.Expected, ExpectedLimit); err != nil {
		return err
	}
	for name, text := range map[string]string{"reason": r.Reason, "evidence": r.Evidence, "expected": r.Expected} {
		if strings.ContainsFunc(text, isHiddenControl) {
			return validate.Errorf("%s contains a control character; only newlines and tabs are allowed", name)
		}
	}
	switch {
	case len(r.Steps) == 0:
		return validate.Errorf("a run needs at least 1 step")
	case len(r.Steps) > MaxSteps:
		return validate.Errorf("%d steps; the limit is %d", len(r.Steps), MaxSteps)
	}
	return nil
}

// validateCaptures checks this step's capture names and that every {{name}}
// in its arguments was captured by an earlier step.
func (s Step) validateCaptures(earlier map[string]bool) error {
	for _, name := range slices.Sorted(maps.Keys(s.Capture)) {
		path := s.Capture[name]
		if !captureName.MatchString(name) {
			return validate.Errorf("capture name %q must be lower case letters, digits and _", name)
		}
		if !strings.HasPrefix(path, ".") {
			return validate.Errorf("capture %s: the path %q must start with a dot, like .update.id", name, path)
		}
		if len(path) > CaptureLimit {
			return validate.Errorf("capture %s: the path is %d bytes; the limit is %d", name, len(path), CaptureLimit)
		}
	}
	for i, arg := range s.Args {
		for _, m := range captureRef.FindAllStringSubmatch(arg, -1) {
			if !earlier[m[1]] {
				return argError(i, arg, "uses {{%s}}, which no earlier step captures", m[1])
			}
		}
	}
	return nil
}

// isHiddenControl reports characters that could rewrite what a terminal or
// page shows, such as escape sequences.
func isHiddenControl(r rune) bool {
	return unicode.IsControl(r) && r != '\n' && r != '\t'
}

func checkArgLimits(args Args) error {
	if len(args) > MaxArgs {
		return validate.Errorf("%d arguments; the limit is %d", len(args), MaxArgs)
	}
	for i, arg := range args {
		if len(arg) > ArgByteLimit {
			return validate.Errorf("argument %d is %d bytes; the limit is %d", i+1, len(arg), ArgByteLimit)
		}
		if strings.ContainsRune(arg, 0) {
			return argError(i, arg, "contains a NUL byte, which no command can receive")
		}
	}
	return nil
}

func requireEmpty(tool Tool, fields map[string]string) error {
	for _, name := range []string{"profile", "region", "context", "namespace"} {
		if fields[name] != "" {
			return validate.Errorf("target.%s does not apply to %s", name, tool)
		}
	}
	return nil
}

func checkTargetValue(
	field, value string,
	pattern *regexp.Regexp,
	limit int,
	shape string,
) error {
	if value == "" {
		return validate.Errorf("target.%s is required", field)
	}
	if len(value) > limit {
		return validate.Errorf("target.%s is %d bytes; the limit is %d", field, len(value), limit)
	}
	if !pattern.MatchString(value) {
		return validate.Errorf("target.%s %q is not %s", field, value, shape)
	}
	return nil
}
