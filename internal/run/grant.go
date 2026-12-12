package run

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/column/hopper/internal/validate"
)

const (
	MaxGrantDuration = 4 * time.Hour
	MinGrantDuration = time.Minute
	DefaultGrantRuns = 50
	MaxGrantRuns     = 100
	MaxGrantVerbs    = 10
	MaxGrantKinds    = 10
)

// Grant is an agent's request to run a class of writes without asking each
// time (D-16): a scope, how long it lasts and how many runs it covers.
type Grant struct {
	Scope    Scope  `json:"scope" yaml:"scope"`
	Duration string `json:"duration" yaml:"duration"`
	MaxRuns  int    `json:"max_runs,omitempty" yaml:"max_runs"`
	Reason   string `json:"reason" yaml:"reason"`
}

// Scope is what a grant covers, matched against each step's fields: the
// site, the tool, the account (aws) or context and namespace (kubectl), and
// the verbs. An aws verb is service:operation, where the operation may end
// in *. A kubectl verb is a command, or a command and its subcommand, such
// as rollout or rollout restart, on the resource kinds in Kinds. A kubectl
// step must name each object it touches unless Selectors lets it pick them by
// label selector or --all.
type Scope struct {
	Site      Site     `json:"site" yaml:"site"`
	Tool      Tool     `json:"tool" yaml:"tool"`
	Account   string   `json:"account,omitempty" yaml:"account"`
	Context   string   `json:"context,omitempty" yaml:"context"`
	Namespace string   `json:"namespace,omitempty" yaml:"namespace"`
	Verbs     []string `json:"verbs" yaml:"verbs"`
	Kinds     []string `json:"kinds,omitempty" yaml:"kinds"`
	Selectors bool     `json:"selectors,omitempty" yaml:"selectors"`
}

// neverGranted are the tools no grant can cover, and why (D-16).
var neverGranted = map[Tool]string{
	"script":    "a script is shown in full and approved each time",
	"http":      "an http step is approved each time",
	"terraform": "a plan runs the commit's providers with the bastion's admin roles, so Ben approves every plan and apply",
	"gh":        "merges are Ben's",
}

// kubectlNeverGranted are commands that run or copy anything, which no
// grant can bound.
var kubectlNeverGranted = map[string]string{
	"exec": "it runs any command in a container",
	"cp":   "it copies any file in or out of a container",
}

var kubectlReads = map[string]bool{
	"get": true, "describe": true, "logs": true, "top": true, "events": true, "explain": true,
	"api-resources": true, "api-versions": true, "cluster-info": true, "version": true, "diff": true,
	"wait": true, "auth": true, "rollout status": true, "rollout history": true,
}

var awsVerbPattern = regexp.MustCompile(`^([a-z0-9][a-z0-9.-]*):(\*|[a-z0-9][a-z0-9-]*\*?)$`)

// ParseGrant reads a grant file. Unknown fields and extra documents are
// errors, as in a run file.
func ParseGrant(data []byte) (*Grant, error) {
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	var g Grant
	if err := dec.Decode(&g); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, validate.Errorf("the grant file is empty")
		}
		return nil, validate.Errorf("read grant file: %s", err)
	}
	var extra any
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, validate.Errorf("the grant file must hold one YAML document")
	}
	if err := refuseCutReason(data); err != nil {
		return nil, err
	}
	return &g, nil
}

// refuseCutReason catches an unquoted " #" in a grant's reason, which YAML
// reads as the start of a comment, so Ben would see the reason cut short.
func refuseCutReason(data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return validate.Errorf("read grant file: %s", err)
	}
	if len(doc.Content) == 0 {
		return nil
	}
	return checkCut(doc.Content[0], "reason")
}

func (g *Grant) Validate() error {
	if err := g.Scope.Validate(); err != nil {
		return err
	}
	if _, err := g.Length(); err != nil {
		return err
	}
	if g.MaxRuns < 0 || g.MaxRuns > MaxGrantRuns {
		return validate.Errorf("max_runs is %d; it must be 1 to %d (leave it out for %d)", g.MaxRuns, MaxGrantRuns, DefaultGrantRuns)
	}
	if err := validate.Text("reason", g.Reason, ReasonLimit); err != nil {
		return err
	}
	if strings.ContainsFunc(g.Reason, isHiddenControl) {
		return validate.Errorf("reason contains a control character; only newlines and tabs are allowed")
	}
	return nil
}

// Length is how long the grant asks to last.
func (g *Grant) Length() (time.Duration, error) {
	return GrantLength(g.Duration)
}

// GrantLength parses a grant's duration, such as 30m or 2h, and checks it is
// whole minutes from 1 minute to 4 hours.
func GrantLength(raw string) (time.Duration, error) {
	if strings.TrimSpace(raw) == "" {
		return 0, validate.Errorf("duration is required, such as 30m or 2h; the limit is %s", formatHours(MaxGrantDuration))
	}
	d, err := time.ParseDuration(raw)
	if err != nil {
		return 0, validate.Errorf("duration %q is not a duration such as 30m or 2h", raw)
	}
	if d < MinGrantDuration || d > MaxGrantDuration {
		return 0, validate.Errorf("duration is %s; it must be %s to %s", d, MinGrantDuration, formatHours(MaxGrantDuration))
	}
	if d%time.Minute != 0 {
		return 0, validate.Errorf("duration is %s; it must be whole minutes, such as 30m or 1h30m", d)
	}
	return d, nil
}

// Runs is the run cap, the default if the grant gives none.
func (g *Grant) Runs() int {
	if g.MaxRuns == 0 {
		return DefaultGrantRuns
	}
	return g.MaxRuns
}

func formatHours(d time.Duration) string {
	return fmt.Sprintf("%d hours", int(d.Hours()))
}

func (s Scope) Validate() error {
	if err := s.validateSite(); err != nil {
		return err
	}
	if why, never := neverGranted[s.Tool]; never {
		return validate.Errorf("tool %s is never granted: %s", s.Tool, why)
	}
	switch s.Tool {
	case ToolAWS:
		return s.validateAWS()
	case ToolKubectl:
		return s.validateKubectl()
	case "":
		return validate.Errorf("scope.tool is required: aws or kubectl")
	default:
		return validate.Errorf("scope.tool %q cannot be granted; use aws or kubectl", s.Tool)
	}
}

func (s Scope) validateSite() error {
	switch s.Site {
	case SiteLaptop, SiteBastion:
		return nil
	case SitePCI:
		return validate.Errorf("a grant for site pci is refused: writes to PCI are never granted, so raise each PCI run on its own")
	case SiteProxy:
		return validate.Errorf("a grant for site proxy is refused: http steps are never granted")
	case "":
		return validate.Errorf("scope.site is required: laptop or bastion")
	}
	return validate.Errorf("scope.site %q does not exist; a grant is for laptop or bastion", s.Site)
}

func (s Scope) validateAWS() error {
	if err := requireEmptyScope(ToolAWS, map[string]string{"context": s.Context, "namespace": s.Namespace}); err != nil {
		return err
	}
	if len(s.Kinds) > 0 || s.Selectors {
		return validate.Errorf("scope.kinds and scope.selectors do not apply to aws")
	}
	if !accountIDPattern.MatchString(s.Account) {
		return validate.Errorf("scope.account must be a 12-digit AWS account ID, not %q", s.Account)
	}
	if err := checkVerbCount(s.Verbs); err != nil {
		return err
	}
	reads := 0
	for i, v := range s.Verbs {
		m := awsVerbPattern.FindStringSubmatch(v)
		if m == nil {
			return validate.Errorf("verb %d %q is not service:operation, such as eks:update-nodegroup-version or autoscaling:set-*", i+1, v)
		}
		if m[1] == "configure" {
			return validate.Errorf("verb %d %q: aws configure is never granted", i+1, v)
		}
		ops := awsVerbOperations(v)
		if len(ops) == 0 {
			return validate.Errorf("verb %d %q covers no operation a grant can cover; those are %s",
				i+1, v, strings.Join(GrantableAWSOperations(), ", "))
		}
		if !slices.ContainsFunc(ops, func(op string) bool { return !awsReadOnly(op) }) {
			reads++
		}
	}
	if reads == len(s.Verbs) {
		return validate.Errorf("every verb only reads, and there are no read grants: reads run from the devbox")
	}
	return nil
}

func awsReadOnly(op string) bool {
	return strings.HasPrefix(op, "describe") || strings.HasPrefix(op, "list") || strings.HasPrefix(op, "get")
}

func (s Scope) validateKubectl() error {
	if s.Account != "" {
		return validate.Errorf("scope.account does not apply to kubectl; give scope.context")
	}
	if err := checkScopeValue("context", s.Context, contextPattern, 253, "a kube context name"); err != nil {
		return err
	}
	if s.Namespace != AllNamespaces {
		if err := checkScopeValue("namespace", s.Namespace, namespacePattern, 63, `a namespace name, or "*" for any`); err != nil {
			return err
		}
	}
	if err := checkVerbCount(s.Verbs); err != nil {
		return err
	}
	reads := 0
	for i, v := range s.Verbs {
		if err := checkKubectlVerb(v); err != nil {
			return validate.Errorf("verb %d %q: %s", i+1, v, err)
		}
		if kubectlReads[v] || kubectlReads[strings.Fields(v)[0]] {
			reads++
		}
	}
	if reads == len(s.Verbs) {
		return validate.Errorf("every verb only reads, and there are no read grants: reads run from the devbox")
	}
	if len(s.Kinds) == 0 {
		return validate.Errorf("scope.kinds is required for kubectl, such as [deployment]: a grant names the kinds it touches")
	}
	if len(s.Kinds) > MaxGrantKinds {
		return validate.Errorf("%d kinds; the limit is %d", len(s.Kinds), MaxGrantKinds)
	}
	for i, k := range s.Kinds {
		if err := s.checkKind(k); err != nil {
			return validate.Errorf("kind %d %q: %s", i+1, k, err)
		}
	}
	return nil
}

// checkKind refuses a kind a namespace grant could never cover: one that is
// cluster-wide, or one hopper cannot prove lives in a namespace.
func (s Scope) checkKind(k string) error {
	if !kubectlWord.MatchString(k) {
		return errors.New("not a lower-case resource kind, such as deployment or deploy")
	}
	if s.Namespace == AllNamespaces {
		return nil
	}
	switch ScopeOf(k) {
	case KindCluster:
		return fmt.Errorf(`it is cluster-wide, outside namespace %s; a grant for it needs namespace "*"`, s.Namespace)
	case KindUnknown:
		return fmt.Errorf(`hopper cannot tell whether it lives in a namespace, so it needs namespace "*"`)
	}
	return nil
}

func checkKubectlVerb(v string) error {
	words := strings.Split(v, " ")
	command := words[0]
	if why, never := kubectlNeverGranted[command]; never {
		return fmt.Errorf("kubectl %s is never granted: %s", command, why)
	}
	if command == "config" || !kubectlCommands[command] {
		return errors.New("not a kubectl command hopper runs")
	}
	if len(words) > 2 || (len(words) == 2 && (!kubectlGroups[command] || !kubectlWord.MatchString(words[1]))) {
		return errors.New("a verb is a kubectl command, or a command and its subcommand such as rollout restart")
	}
	if !kubectlVerbGrantable(v) {
		return fmt.Errorf("not a verb a grant covers; a grant covers only verbs whose every flag hopper reads: %s",
			strings.Join(GrantableKubectlVerbs(), ", "))
	}
	return nil
}

func checkVerbCount(verbs []string) error {
	switch {
	case len(verbs) == 0:
		return validate.Errorf("scope.verbs needs at least 1 verb")
	case len(verbs) > MaxGrantVerbs:
		return validate.Errorf("%d verbs; the limit is %d", len(verbs), MaxGrantVerbs)
	}
	return nil
}

func requireEmptyScope(tool Tool, fields map[string]string) error {
	for _, name := range []string{"context", "namespace"} {
		if fields[name] != "" {
			return validate.Errorf("scope.%s does not apply to %s", name, tool)
		}
	}
	return nil
}

func checkScopeValue(
	field, value string,
	pattern *regexp.Regexp,
	limit int,
	shape string,
) error {
	if value == "" {
		return validate.Errorf("scope.%s is required", field)
	}
	if len(value) > limit || !pattern.MatchString(value) {
		return validate.Errorf("scope.%s %q is not %s", field, value, shape)
	}
	return nil
}

// Words is the scope in plain words, as the card and the agent see it.
func (s Scope) Words() string {
	where := map[Site]string{SiteLaptop: "on the laptop", SiteBastion: "on the bastion"}[s.Site]
	if s.Tool == ToolAWS {
		return fmt.Sprintf("aws %s in account %s, %s", orList(s.Verbs), s.Account, where)
	}
	what := "kubectl " + orList(s.Verbs) + " on " + orList(s.Kinds)
	if s.Selectors {
		what += " by name, label selector or --all"
	} else {
		what += " by name"
	}
	namespace := "namespace " + s.Namespace
	if s.Namespace == AllNamespaces {
		namespace = "any namespace"
	}
	return fmt.Sprintf("%s in %s of context %s, %s", what, namespace, s.Context, where)
}

func orList(items []string) string {
	switch len(items) {
	case 0:
		return ""
	case 1:
		return items[0]
	}
	return strings.Join(items[:len(items)-1], ", ") + " or " + items[len(items)-1]
}
