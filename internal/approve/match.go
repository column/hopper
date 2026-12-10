package approve

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/column/hopper/internal/run"
)

// GrantStep is a step as a grant sees it: composed and resolved on this
// laptop, never the text the agent wrote.
type GrantStep struct {
	Site     run.Site
	Command  run.Command
	Resolved run.Resolved
}

// Match reports whether a step falls inside a grant's scope, and if not,
// why. It matches on fields only: the site, the tool, the account or context
// and namespace the step resolves to, and the action read from its
// arguments.
func Match(s run.Scope, st GrantStep) (bool, string) {
	if err := s.Validate(); err != nil {
		return false, "the grant is not valid: " + err.Error()
	}
	if st.Site == run.SitePCI {
		return false, "PCI steps are never granted"
	}
	if slices.ContainsFunc(st.Command.Argv, func(a string) bool { return strings.Contains(a, "{{") }) {
		return false, "a step that uses a captured value is never granted, since the value is not known until it runs"
	}
	if st.Site != s.Site {
		return false, fmt.Sprintf("the step runs on %s, not %s", st.Site, s.Site)
	}
	if st.Command.Tool != s.Tool {
		return false, fmt.Sprintf("the step is %s, not %s", st.Command.Tool, s.Tool)
	}
	switch s.Tool {
	case run.ToolAWS:
		return matchAWS(s, st)
	case run.ToolKubectl:
		return matchKubectl(s, st)
	}
	return false, fmt.Sprintf("%s steps are never granted", s.Tool)
}

func matchAWS(s run.Scope, st GrantStep) (bool, string) {
	if st.Resolved.AccountID != s.Account {
		return false, fmt.Sprintf("the step lands in account %q, not %s", st.Resolved.AccountID, s.Account)
	}
	args, region, ok := awsArgs(st.Command)
	if !ok {
		return false, "hopper cannot read the step's arguments apart from its target"
	}
	if !slices.ContainsFunc(s.Verbs, func(v string) bool { return run.AWSVerbMatches(v, args[0], args[1]) }) {
		return false, fmt.Sprintf("%s:%s is not one of the granted verbs", args[0], args[1])
	}
	if err := run.CheckAWSCall(args, s.Account, region); err != nil {
		return false, "hopper cannot prove the step stays in scope: " + err.Error()
	}
	return true, ""
}

// awsArgs is the agent's arguments, after the profile and region hopper puts
// first, and that region.
func awsArgs(c run.Command) (run.Args, string, bool) {
	argv := c.Argv
	if len(argv) < 7 || argv[0] != "aws" || argv[1] != "--profile" || argv[3] != "--region" {
		return nil, "", false
	}
	return argv[5:], argv[4], true
}

// matchKubectl grants only what it can prove is in scope: the context and
// namespace hopper put first, a verb whose every flag it knows, and every
// resource the step names, each of a granted kind that lives in the granted
// namespace.
func matchKubectl(s run.Scope, st GrantStep) (bool, string) {
	if st.Resolved.Context != s.Context {
		return false, fmt.Sprintf("the step uses context %q, not %s", st.Resolved.Context, s.Context)
	}
	if s.Namespace != run.AllNamespaces && st.Command.Namespace != s.Namespace {
		return false, fmt.Sprintf("the step's namespace is %s, not %s", describeNamespace(st.Command.Namespace), s.Namespace)
	}
	args, ok := kubectlArgs(st.Command, s.Context)
	if !ok {
		return false, "hopper cannot read the step's arguments apart from its target"
	}
	call, err := run.ParseKubectlCall(args)
	if err != nil {
		return false, "hopper cannot prove the step stays in scope: " + err.Error()
	}
	if !slices.ContainsFunc(s.Verbs, func(v string) bool { return call.Verb == v || strings.HasPrefix(call.Verb, v+" ") }) {
		return false, fmt.Sprintf("kubectl %s is not one of the granted verbs", call.Verb)
	}
	for _, r := range call.Resources {
		if ok, why := kindInScope(s, r.Kind); !ok {
			return false, why
		}
		if r.Name == "" && !s.Selectors {
			return false, fmt.Sprintf("the step picks %s objects by label selector or --all, and the grant covers only objects by name", r.Kind)
		}
	}
	if call.Selects && !s.Selectors {
		return false, "the step also picks objects by a selector or --all, and the grant covers only objects by name"
	}
	return true, ""
}

// kubectlArgs is the agent's arguments, after the context and namespace
// hopper puts first.
func kubectlArgs(c run.Command, context string) (run.Args, bool) {
	prefix := []string{"kubectl", "--context", context}
	if c.Namespace != "" && c.Namespace != run.AllNamespaces {
		prefix = append(prefix, "-n", c.Namespace)
	}
	if len(c.Argv) <= len(prefix) || !slices.Equal(c.Argv[:len(prefix)], prefix) {
		return nil, false
	}
	return c.Argv[len(prefix):], true
}

// kindInScope checks one resource kind. It must be one the grant names; a
// cluster-wide kind, or one hopper does not know, also needs a grant for
// every namespace.
func kindInScope(s run.Scope, kind string) (bool, string) {
	named := slices.ContainsFunc(s.Kinds, func(g string) bool { return run.CanonicalKind(g) == kind })
	if run.ScopeOf(kind) == run.KindNamespaced {
		if !named {
			return false, fmt.Sprintf("kind %s is not one of the granted kinds", kind)
		}
		return true, ""
	}
	where := "is cluster-wide"
	if run.ScopeOf(kind) == run.KindUnknown {
		where = "may not live in a namespace"
	}
	if s.Namespace != run.AllNamespaces || !named {
		return false, fmt.Sprintf(`kind %s %s; only a grant for namespace "*" that names it covers it`, kind, where)
	}
	return true, ""
}

func describeNamespace(ns string) string {
	switch ns {
	case "":
		return "the context's default"
	case run.AllNamespaces:
		return "all namespaces"
	}
	return ns
}

// cover finds, for each step, the first grant live at now whose scope it
// falls inside. A run is covered only when every step is; otherwise the
// whole run asks Ben, and why names the first step no grant covers.
func cover(
	grants []Grant,
	now time.Time,
	steps []GrantStep,
) (ids []string, why string) {
	live := slices.DeleteFunc(slices.Clone(grants), func(g Grant) bool { return !g.Live(now) })
	if len(live) == 0 {
		return nil, "no grant is live"
	}
	ids = make([]string, len(steps))
	for i, st := range steps {
		var reasons []string
		for _, g := range live {
			ok, reason := Match(g.Asked.Scope, st)
			if ok {
				ids[i] = g.ID
				break
			}
			reasons = append(reasons, g.ID+": "+reason)
		}
		if ids[i] == "" {
			return nil, fmt.Sprintf("step %d is outside every live grant (%s)", i+1, strings.Join(reasons, "; "))
		}
	}
	return ids, ""
}

// Live reports whether a grant can approve a run at now: approved, not
// revoked, not expired, and under its run cap.
func (g Grant) Live(now time.Time) bool {
	return g.Decision == Approved && g.RevokedAt.IsZero() && now.Before(g.ExpiresAt) && g.Used < g.MaxRuns
}
