package run

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/validate"
)

// AllNamespaces is the namespace recorded for a kubectl step that passes -A.
const AllNamespaces = "*"

type Command struct {
	Tool Tool     `json:"tool"`
	Argv []string `json:"argv"`
	// Namespace is the target's namespace, AllNamespaces, or empty for the
	// context's default namespace.
	Namespace string `json:"namespace,omitempty"`
	Action    Action `json:"action"`
	// Files are a script step's attachments, by name, which it runs beside.
	Files map[string][]byte `json:"files,omitempty"`
	HTTP  *HTTPCall         `json:"http,omitempty"`
}

var (
	profilePattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@+-]*$`)
	regionPattern    = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	contextPattern   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:/@+-]*$`)
	namespacePattern = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
	awsWordPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)
)

type flagRule struct {
	name string
	why  string
}

const (
	fromRegion    = "which comes from target.region"
	fromProfile   = "which comes from target.profile"
	fromContext   = "which comes from target.context"
	fromNamespace = "which comes from target.namespace"
	overridesKube = "which overrides the cluster or credentials that target.context selects"
	otherConfig   = "which points kubectl at another config"
)

// The aws CLI accepts any unambiguous prefix of a long option, so --regi and
// --endp are --region and --endpoint-url. Each rule matches its prefixes too.
var awsTargetFlags = []flagRule{
	{"profile", fromProfile},
	{"region", fromRegion},
	{"endpoint-url", "which sends the call somewhere other than the target's account"},
}

// kubectl needs exact long flag names, with _ read as -.
var kubectlTargetFlags = map[string]string{
	"context":                  fromContext,
	"namespace":                fromNamespace,
	"cluster":                  overridesKube,
	"server":                   overridesKube,
	"user":                     overridesKube,
	"token":                    overridesKube,
	"as":                       overridesKube,
	"as-group":                 overridesKube,
	"as-uid":                   overridesKube,
	"username":                 overridesKube,
	"password":                 overridesKube,
	"certificate-authority":    overridesKube,
	"client-certificate":       overridesKube,
	"client-key":               overridesKube,
	"insecure-skip-tls-verify": overridesKube,
	"tls-server-name":          overridesKube,
	"kubeconfig":               otherConfig,
	"kuberc":                   otherConfig,
}

var kubectlTargetShorthands = map[rune]flagRule{
	'n': {"namespace", fromNamespace},
	's': {"server", overridesKube},
}

var kubectlCommands = map[string]bool{
	"annotate": true, "api-resources": true, "api-versions": true, "apply": true, "auth": true,
	"autoscale": true, "certificate": true, "cluster-info": true, "cordon": true, "cp": true,
	"create": true, "delete": true, "describe": true, "diff": true, "drain": true, "events": true,
	"exec": true, "explain": true, "expose": true, "get": true, "label": true, "logs": true,
	"patch": true, "replace": true, "rollout": true, "run": true, "scale": true, "set": true,
	"taint": true, "top": true, "uncordon": true, "version": true, "wait": true,
}

func (s Step) compose(site Site, files map[string][]byte) (Command, error) {
	switch s.Tool {
	case ToolAWS, ToolKubectl:
		return s.composeCLI(site)
	case ToolScript:
		return composeScript(site, s, files)
	case ToolHTTP:
		return composeHTTP(site, s)
	case ToolGH, ToolDepot:
		return s.composeCI(site)
	case ToolTerraform:
		return s.composeTerraform(site)
	case "":
		return Command{}, validate.Errorf("tool is required: aws, kubectl, script, http, gh, depot or terraform")
	default:
		return Command{}, validate.Errorf("tool %q is not supported yet; use aws, kubectl, script, http, gh, depot or terraform", s.Tool)
	}
}

// composeCI composes a gh or depot step, which reruns CI with Ben's own
// login and so runs only on the laptop.
func (s Step) composeCI(site Site) (Command, error) {
	if site != SiteLaptop {
		return Command{}, validate.Errorf("tool %s runs only on the laptop site, with Ben's own login", s.Tool)
	}
	if err := s.onlyFields("target", "args"); err != nil {
		return Command{}, err
	}
	if err := checkArgLimits(s.Args); err != nil {
		return Command{}, err
	}
	if s.Tool == ToolGH {
		return composeGH(s.Target, s.Args)
	}
	return composeDepot(s.Target, s.Args)
}

func (s Step) composeCLI(site Site) (Command, error) {
	if site == SiteProxy {
		return Command{}, validate.Errorf("site proxy runs only http steps")
	}
	if err := s.onlyFields("target", "args"); err != nil {
		return Command{}, err
	}
	if err := checkArgLimits(s.Args); err != nil {
		return Command{}, err
	}
	cmd, err := s.composeTool()
	if err != nil || site != SitePCI {
		return cmd, err
	}
	if v := s.Classify(cmd); v.Class == pci.Never {
		return Command{}, validate.Errorf("refused on the pci site, never table row %s: %s", v.Row, v.Reason)
	}
	return cmd, nil
}

// Classify is the pci class of a composed pci step.
func (s Step) Classify(cmd Command) pci.Verdict {
	return pci.Classify(pci.Step{Tool: string(s.Tool), Namespace: cmd.Namespace, Args: s.Args})
}

func (s Step) composeTool() (Command, error) {
	switch s.Tool {
	case ToolAWS:
		return composeAWS(s.Target, s.Args)
	}
	return composeKubectl(s.Target, s.Args)
}

// onlyFields refuses any field the step's tool does not take.
func (s Step) onlyFields(allowed ...string) error {
	given := []struct {
		name string
		set  bool
	}{
		{"target", s.Target != (Target{})},
		{"args", len(s.Args) > 0},
		{"file", s.File != ""},
		{"method", s.Method != ""},
		{"resource", s.Resource != ""},
		{"path", s.Path != ""},
		{"body", s.Body != ""},
	}
	for _, f := range given {
		if f.set && !slices.Contains(allowed, f.name) {
			return validate.Errorf("%s does not apply to %s steps", f.name, s.Tool)
		}
	}
	return nil
}

func composeAWS(t Target, args Args) (Command, error) {
	if err := requireEmpty(ToolAWS, map[string]string{"context": t.Context, "namespace": t.Namespace, "repo": t.Repo, "org": t.Org, "ref": t.Ref, "root": t.Root}); err != nil {
		return Command{}, err
	}
	if err := checkTargetValue("profile", t.Profile, profilePattern, 128, "an AWS profile name"); err != nil {
		return Command{}, err
	}
	if err := checkTargetValue("region", t.Region, regionPattern, 32, "a region like us-west-2"); err != nil {
		return Command{}, err
	}
	if len(args) < 2 || !awsWordPattern.MatchString(args[0]) || !awsWordPattern.MatchString(args[1]) {
		return Command{}, validate.Errorf("aws args start with the service and the operation, like [eks, describe-cluster]; put options after them")
	}
	if args[0] == "configure" {
		return Command{}, validate.Errorf("aws configure is refused: it changes the AWS config that targets resolve from")
	}
	for i, arg := range args {
		if err := checkAWSArg(i, arg); err != nil {
			return Command{}, err
		}
	}
	argv := append([]string{"aws", "--profile", t.Profile, "--region", t.Region}, args...)
	return Command{Tool: ToolAWS, Argv: argv, Action: awsAction(args)}, nil
}

func checkAWSArg(i int, arg string) error {
	name, ok := longFlagName(arg)
	if !ok {
		return nil
	}
	for _, rule := range awsTargetFlags {
		if !strings.HasPrefix(rule.name, name) {
			continue
		}
		if name == rule.name {
			return argError(i, arg, "sets --%s, %s", rule.name, rule.why)
		}
		return argError(i, arg, "sets --%s (the aws CLI accepts abbreviations), %s", rule.name, rule.why)
	}
	return nil
}

func composeKubectl(t Target, args Args) (Command, error) {
	if err := requireEmpty(ToolKubectl, map[string]string{"profile": t.Profile, "region": t.Region, "repo": t.Repo, "org": t.Org, "ref": t.Ref, "root": t.Root}); err != nil {
		return Command{}, err
	}
	if err := checkTargetValue("context", t.Context, contextPattern, 253, "a kube context name"); err != nil {
		return Command{}, err
	}
	if t.Namespace != "" {
		if err := checkTargetValue("namespace", t.Namespace, namespacePattern, 63, "a namespace name"); err != nil {
			return Command{}, err
		}
	}
	if err := checkKubectlCommand(args); err != nil {
		return Command{}, err
	}
	allNamespaces := false
	for i, arg := range args {
		all, err := checkKubectlArg(i, arg)
		if err != nil {
			return Command{}, err
		}
		allNamespaces = allNamespaces || all
	}
	namespace := t.Namespace
	if allNamespaces {
		if namespace != "" {
			return Command{}, validate.Errorf("-A (--all-namespaces) conflicts with target.namespace %q; drop one", namespace)
		}
		namespace = AllNamespaces
	}
	argv := []string{"kubectl", "--context", t.Context}
	if t.Namespace != "" {
		argv = append(argv, "-n", t.Namespace)
	}
	argv = append(argv, args...)
	return Command{Tool: ToolKubectl, Argv: argv, Namespace: namespace, Action: kubectlAction(args)}, nil
}

func checkKubectlCommand(args Args) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return validate.Errorf("kubectl args start with the command, like [get, pods]; put flags after it")
	}
	switch command := args[0]; {
	case command == "config":
		return validate.Errorf("kubectl config is refused: it changes the kubeconfig that targets resolve from")
	case !kubectlCommands[command]:
		return validate.Errorf("kubectl %q is not a command hopper runs; plugins and interactive commands are refused", command)
	}
	return nil
}

// checkKubectlArg reports whether arg asks for all namespaces, or an error if
// it sets the target. Every argument is checked, including those after --,
// because a flag that takes a value can swallow the -- itself. A cluster of
// short flags is refused if any letter in it is a target flag, since a letter
// after one that takes a value is that value, and hopper does not know which
// flags take values.
func checkKubectlArg(i int, arg string) (bool, error) {
	if name, ok := longFlagName(arg); ok {
		if name == "all-namespaces" {
			return true, nil
		}
		if why, refused := kubectlTargetFlags[name]; refused {
			return false, argError(i, arg, "sets --%s, %s", name, why)
		}
		return false, nil
	}
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return false, nil
	}
	all := false
	for _, c := range arg[1:] {
		if c == 'A' {
			all = true
		}
		if rule, refused := kubectlTargetShorthands[c]; refused {
			return false, argError(i, arg, "sets -%c (--%s), %s; give each short flag as its own argument", c, rule.name, rule.why)
		}
	}
	return all, nil
}

func longFlagName(arg string) (string, bool) {
	if !strings.HasPrefix(arg, "--") {
		return "", false
	}
	name, _, _ := strings.Cut(strings.TrimLeft(arg, "-"), "=")
	if name == "" {
		return "", false
	}
	return strings.ReplaceAll(strings.ToLower(name), "_", "-"), true
}

// FormatArgv shows an argument list exactly: each argument Go-quoted, so
// spaces, quotes and invisible characters are all visible.
func FormatArgv(argv []string) string {
	quoted := make([]string, len(argv))
	for i, arg := range argv {
		quoted[i] = strconv.Quote(arg)
	}
	return "[" + strings.Join(quoted, ", ") + "]"
}
