package run

import (
	"regexp"
	"slices"
	"strings"
)

// Action is what a step does, read from its arguments: an aws service and
// operation, a kubectl verb and the resource kinds it names, or an http
// method and resource. The approval
// card shows it and grants match on it.
type Action struct {
	Service   string   `json:"service,omitempty"`
	Operation string   `json:"operation,omitempty"`
	Verb      string   `json:"verb,omitempty"`
	Kinds     []string `json:"kinds,omitempty"`
	// Resource is an http step's internalappsproxy resource; Verb is its
	// method.
	Resource string `json:"resource,omitempty"`
}

func (a Action) String() string {
	if a.Service != "" {
		return a.Service + " " + a.Operation
	}
	if a.Resource != "" {
		return a.Verb + " " + a.Resource
	}
	if len(a.Kinds) == 0 {
		return a.Verb
	}
	return a.Verb + " " + strings.Join(a.Kinds, ",")
}

func awsAction(args Args) Action {
	return Action{Service: args[0], Operation: args[1]}
}

var kubectlWord = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)

// kubectlGroups are commands whose next word is a subcommand, so the verb is
// both words: rollout restart, set image.
var kubectlGroups = map[string]bool{"rollout": true, "set": true, "auth": true, "certificate": true, "apply": true}

func kubectlAction(args Args) Action {
	command, rest := args[0], args[1:]
	verb := command
	if kubectlGroups[command] && len(rest) > 0 && kubectlWord.MatchString(rest[0]) {
		verb += " " + rest[0]
		rest = rest[1:]
	}
	return Action{Verb: verb, Kinds: kubectlKinds(command, rest)}
}

// kubectlKinds reads the resource kinds from the first argument after the
// verb, such as pods, deploy/api or pods,svc. A kind hopper cannot read
// with certainty is left out, so a grant that names kinds does not match.
func kubectlKinds(command string, rest Args) []string {
	switch command {
	case "cordon", "uncordon", "drain":
		return []string{"node"}
	case "run":
		return []string{"pod"}
	case "auth", "certificate", "version", "api-resources", "api-versions", "cluster-info", "events", "apply", "replace", "diff", "cp", "wait":
		return nil
	}
	if len(rest) == 0 || isFlag(rest[0]) {
		return nil
	}
	if command == "logs" || command == "exec" {
		if !strings.Contains(rest[0], "/") {
			return []string{"pod"}
		}
	}
	var kinds []string
	for part := range strings.SplitSeq(rest[0], ",") {
		kind, _, _ := strings.Cut(part, "/")
		kind = strings.ToLower(kind)
		if kubectlWord.MatchString(kind) && !slices.Contains(kinds, kind) {
			kinds = append(kinds, kind)
		}
	}
	return kinds
}

func isFlag(arg string) bool {
	return strings.HasPrefix(arg, "-")
}
