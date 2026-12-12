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
	// ReasonLimit bounds Ben's reason for a denial.
	ReasonLimit  = 300
	SummaryLimit = 240
	TitleLimit   = 60
	MaxSteps     = 10
	MaxArgs      = 100
	ArgByteLimit = 4096
	CaptureLimit = 200
)

var (
	captureName = regexp.MustCompile(`^[a-z_][a-z0-9_]*$`)
	captureRef  = regexp.MustCompile(`\{\{([A-Za-z0-9_]+)\}\}`)
)

// Validate checks the summary, each step's title and the limits, and
// composes every step, so a run that passes is one the laptop can show and
// execute exactly.
func (r *Request) Validate() error {
	if err := r.validateText(); err != nil {
		return err
	}
	_, err := r.Compose()
	return err
}

// Overview is what the card shows at its head: the summary, or the reason of
// a run raised before runs had a summary.
func (r *Request) Overview() string {
	if r.Summary != "" {
		return r.Summary
	}
	return r.Reason
}

func (r *Request) validateText() error {
	if err := validate.Text("summary", r.Summary, SummaryLimit); err != nil {
		return err
	}
	if strings.ContainsFunc(r.Summary, isHiddenControl) {
		return validate.Errorf("summary contains a control character; only newlines and tabs are allowed")
	}
	for i, s := range r.Steps {
		if err := validate.Text("title", s.Title, TitleLimit); err != nil {
			return stepError(i, err)
		}
		if strings.ContainsFunc(s.Title, unicode.IsControl) {
			return stepError(i, validate.Errorf("title must be one line, with no control characters"))
		}
	}
	return nil
}

// Compose validates the run and returns each step's command, in order.
func (r *Request) Compose() ([]Command, error) {
	if err := r.validateFields(); err != nil {
		return nil, err
	}
	files := r.fileMap()
	captured := map[string]bool{}
	commands := make([]Command, 0, len(r.Steps))
	for i, s := range r.Steps {
		if err := s.validateCaptures(captured); err != nil {
			return nil, stepError(i, err)
		}
		cmd, err := s.compose(r.Site, files)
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
	switch {
	case len(r.Steps) == 0:
		return validate.Errorf("a run needs at least 1 step")
	case len(r.Steps) > MaxSteps:
		return validate.Errorf("%d steps; the limit is %d", len(r.Steps), MaxSteps)
	}
	return r.validateFiles()
}

// validateCaptures checks this step's capture names and that every {{name}}
// in its arguments was captured by an earlier step.
func (s Step) validateCaptures(earlier map[string]bool) error {
	for _, name := range slices.Sorted(maps.Keys(s.Capture)) {
		path := s.Capture[name]
		if !captureName.MatchString(name) {
			return validate.Errorf("capture name %q must be lower case letters, digits and _", name)
		}
		if len(path) > CaptureLimit {
			return validate.Errorf("capture %s: the path is %d bytes; the limit is %d", name, len(path), CaptureLimit)
		}
		if _, err := parseCapturePath(path); err != nil {
			return validate.Errorf("capture %s: %s", name, err)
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

// Uses is the captured values the step's arguments use, by name.
func (s Step) Uses() []string {
	var names []string
	for _, arg := range s.Args {
		for _, m := range captureRef.FindAllStringSubmatch(arg, -1) {
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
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
	for _, name := range []string{"profile", "region", "context", "namespace", "repo", "org", "ref", "root"} {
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
