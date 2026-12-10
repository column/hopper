package pci

import (
	"fmt"
	"maps"
	"strings"
)

type flagKind int

const (
	// flagBool never takes the next argument; --x=true or --x=false is allowed.
	flagBool flagKind = iota
	// flagValue takes --x=v, or the next argument as its value.
	flagValue
)

// viewSpec is one allowed read: every flag it may take, and a check of its
// positional arguments. Any other flag, such as -w, -f or a template
// output, asks.
type viewSpec struct {
	flags      map[string]flagKind
	shorts     map[byte]string
	positional func(pos []string) string
}

func with(base map[string]flagKind, more map[string]flagKind) map[string]flagKind {
	all := maps.Clone(base)
	maps.Copy(all, more)
	return all
}

var (
	readFlags = map[string]flagKind{
		"selector": flagValue, "field-selector": flagValue, "all-namespaces": flagBool, "chunk-size": flagValue,
		"request-timeout": flagValue,
	}
	readShorts = map[byte]string{'l': "selector", 'A': "all-namespaces", 'o': "output", 'L': "label-columns"}
)

var viewSpecs = map[string]viewSpec{
	"get": {
		flags: with(readFlags, map[string]flagKind{
			"output": flagValue, "show-labels": flagBool, "label-columns": flagValue, "no-headers": flagBool,
			"show-kind": flagBool, "ignore-not-found": flagBool, "sort-by": flagValue,
		}),
		shorts:     readShorts,
		positional: objects(viewKinds),
	},
	"describe": {
		flags:      with(readFlags, map[string]flagKind{"show-events": flagBool}),
		shorts:     readShorts,
		positional: objects(viewKinds),
	},
	"top": {
		flags:      with(readFlags, map[string]flagKind{"containers": flagBool, "sort-by": flagValue, "no-headers": flagBool}),
		shorts:     readShorts,
		positional: typeThenName(topKinds),
	},
	"rollout status": {
		flags:      map[string]flagKind{"revision": flagValue, "timeout": flagValue, "watch": flagBool, "selector": flagValue, "request-timeout": flagValue},
		shorts:     map[byte]string{'w': "watch", 'l': "selector"},
		positional: objects(rolloutKinds),
	},
	"rollout history": {
		flags:      map[string]flagKind{"revision": flagValue, "output": flagValue, "selector": flagValue, "request-timeout": flagValue},
		shorts:     map[byte]string{'o': "output", 'l': "selector"},
		positional: objects(rolloutKinds),
	},
	"version": {
		flags:      map[string]flagKind{"client": flagBool, "output": flagValue, "request-timeout": flagValue},
		shorts:     map[byte]string{'o': "output"},
		positional: none,
	},
	"api-resources": {
		flags: map[string]flagKind{
			"namespaced": flagBool, "api-group": flagValue, "verbs": flagValue, "output": flagValue, "no-headers": flagBool,
			"sort-by": flagValue, "cached": flagBool, "request-timeout": flagValue,
		},
		shorts:     map[byte]string{'o': "output"},
		positional: none,
	},
	"explain": {
		flags:      map[string]flagKind{"recursive": flagBool, "api-version": flagValue},
		positional: oneFieldPath,
	},
	"auth can-i": {
		flags:      map[string]flagKind{"list": flagBool, "subresource": flagValue, "all-namespaces": flagBool, "quiet": flagBool, "no-headers": flagBool},
		shorts:     map[byte]string{'A': "all-namespaces", 'q': "quiet"},
		positional: canI,
	},
}

// logsSpec is kubectl logs in an infrastructure namespace (A10). -f asks:
// it never ends.
var logsSpec = viewSpec{
	flags: map[string]flagKind{
		"tail": flagValue, "since": flagValue, "since-time": flagValue, "timestamps": flagBool, "container": flagValue,
		"all-containers": flagBool, "previous": flagBool, "limit-bytes": flagValue, "prefix": flagBool, "selector": flagValue,
		"max-log-requests": flagValue, "ignore-errors": flagBool, "request-timeout": flagValue,
	},
	shorts: map[byte]string{'c': "container", 'p': "previous", 'l': "selector"},
}

// split separates flags from positional arguments as kubectl's flag parser
// does, and says why the step asks if a flag is not one the read takes.
func (s viewSpec) split(args []string) ([]string, string) {
	var pos []string
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(pos, args[i+1:]...), ""
		}
		name, value, hasValue, isFlag, why := s.flag(arg)
		if why != "" {
			return nil, why
		}
		if !isFlag {
			pos = append(pos, arg)
			continue
		}
		switch s.flags[name] {
		case flagBool:
			if hasValue && value != "true" && value != "false" {
				return nil, fmt.Sprintf("--%s takes true or false, not %q", name, value)
			}
		case flagValue:
			if !hasValue {
				if i+1 == len(args) {
					return nil, fmt.Sprintf("--%s needs a value", name)
				}
				i++
				value = args[i]
			}
			if name == "output" && !outputs[value] {
				return nil, fmt.Sprintf("-o %q: a read without a card prints only name, json, yaml or wide, since a template can read a file", value)
			}
		}
	}
	return pos, ""
}

func (s viewSpec) flag(arg string) (name, value string, hasValue, isFlag bool, why string) {
	switch {
	case strings.HasPrefix(arg, "--"):
		name, value, hasValue = strings.Cut(arg[2:], "=")
		name = strings.ReplaceAll(name, "_", "-")
	case len(arg) > 1 && arg[0] == '-':
		if len(arg) > 2 && arg[2] != '=' {
			return "", "", false, true, fmt.Sprintf("%q: give each short flag on its own", arg)
		}
		long, ok := s.shorts[arg[1]]
		if !ok {
			return "", "", false, true, fmt.Sprintf("-%c is not a flag this read takes without a card", arg[1])
		}
		name = long
		if len(arg) > 2 {
			value, hasValue = arg[3:], true
		}
	default:
		return "", "", false, false, ""
	}
	if _, ok := s.flags[name]; !ok {
		return "", "", false, true, fmt.Sprintf("--%s is not a flag this read takes without a card", name)
	}
	return name, value, hasValue, true, ""
}

// objects checks TYPE[,TYPE] [NAME...] or TYPE/NAME...: every kind must be
// on the list, spelled exactly.
func objects(kinds map[string]bool) func([]string) string {
	return func(pos []string) string {
		if len(pos) == 0 {
			return "the read names no kind"
		}
		var types, names []string
		if strings.Contains(pos[0], "/") {
			for _, p := range pos {
				kind, name, ok := strings.Cut(p, "/")
				if !ok {
					return fmt.Sprintf("%q: once one argument is TYPE/NAME, every one must be", p)
				}
				types, names = append(types, kind), append(names, name)
			}
		} else {
			types, names = strings.Split(pos[0], ","), pos[1:]
		}
		for _, k := range types {
			if why := kindAllowed(kinds, k); why != "" {
				return why
			}
		}
		for _, n := range names {
			if !objectName.MatchString(n) {
				return fmt.Sprintf("%q is not a plain object name", n)
			}
		}
		return ""
	}
}

func kindAllowed(kinds map[string]bool, k string) string {
	k = strings.ToLower(k)
	switch {
	case kinds[k]:
		return ""
	case configMapKinds[k]:
		return configMapAsk
	}
	return fmt.Sprintf("kind %q is not on the allow table, as spelled; short names ask", k)
}

func typeThenName(kinds map[string]bool) func([]string) string {
	return func(pos []string) string {
		if len(pos) == 0 || len(pos) > 2 {
			return "kubectl top names node or pod, and optionally one name"
		}
		if why := kindAllowed(kinds, pos[0]); why != "" {
			return why
		}
		if len(pos) == 2 && !objectName.MatchString(pos[1]) {
			return fmt.Sprintf("%q is not a plain object name", pos[1])
		}
		return ""
	}
}

func none(pos []string) string {
	if len(pos) > 0 {
		return fmt.Sprintf("%q: this read takes no arguments", pos[0])
	}
	return ""
}

func oneFieldPath(pos []string) string {
	if len(pos) != 1 || !fieldPath.MatchString(pos[0]) {
		return "kubectl explain names one resource or field path, such as pods.spec"
	}
	return ""
}

// canI is auth can-i VERB [TYPE[/NAME]]: a yes or no, whatever it names.
func canI(pos []string) string {
	if len(pos) == 0 || len(pos) > 2 {
		return "kubectl auth can-i names a verb and optionally a resource"
	}
	for _, p := range pos {
		if !fieldPath.MatchString(strings.ReplaceAll(p, "/", ".")) && p != "*" {
			return fmt.Sprintf("%q is not a plain verb or resource", p)
		}
	}
	return ""
}
