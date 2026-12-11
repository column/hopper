package run

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// KubectlCall is what a grantable kubectl step touches, read strictly from
// its arguments.
type KubectlCall struct {
	Verb      string
	Resources []Resource
	// Selects is whether the step picks objects by label or field selector
	// or --all, whatever names it also gives.
	Selects bool
}

// Resource is one resource a step names: its kind, as kubectl's canonical
// singular when hopper knows it, and its name, empty when a selector or
// --all picks the objects.
type Resource struct {
	Kind string
	Name string
}

// KindScope is whether a kind's objects live in a namespace.
type KindScope int

const (
	KindUnknown KindScope = iota
	KindNamespaced
	KindCluster
)

type flagKind int

const (
	// flagBool never takes the next argument; --x=true or --x=false is allowed.
	flagBool flagKind = iota
	// flagValue takes --x=v, or the next argument as its value.
	flagValue
	// flagOptional takes a value only as --x=v, like --dry-run.
	flagOptional
)

type positional int

const (
	// resourcesOnly is TYPE NAME..., TYPE/NAME... or TYPE,TYPE NAME: the zero
	// value, so a verb that names no positional takes this.
	resourcesOnly positional = iota //nolint:unused // named for the reader; only the zero value uses it
	// resourcesAndPairs also takes key=value and key- arguments, as label,
	// annotate and set do.
	resourcesAndPairs
	// resourcesAndTaints also takes key=value:effect, key:effect and key-.
	resourcesAndTaints
	// nodeNames is plain node names, as drain, cordon and uncordon take.
	nodeNames
)

type kubectlSpec struct {
	flags      map[string]flagKind
	shorts     map[byte]string
	positional positional
}

func flags(sets ...map[string]flagKind) map[string]flagKind {
	all := map[string]flagKind{}
	for _, s := range sets {
		maps.Copy(all, s)
	}
	return all
}

var (
	commonFlags   = map[string]flagKind{"dry-run": flagOptional, "output": flagValue, "field-manager": flagValue, "request-timeout": flagValue}
	selectorFlags = map[string]flagKind{"selector": flagValue, "all": flagBool, "field-selector": flagValue}
	commonShorts  = map[byte]string{'o': "output", 'l': "selector"}
	rolloutSpec   = kubectlSpec{
		flags: flags(commonFlags, map[string]flagKind{
			"selector": flagValue, "to-revision": flagValue, "revision": flagValue, "timeout": flagValue, "watch": flagBool,
		}),
		shorts: map[byte]string{'o': "output", 'l': "selector", 'w': "watch"},
	}
	labelSpec = kubectlSpec{
		flags: flags(commonFlags, selectorFlags, map[string]flagKind{
			"overwrite": flagBool, "resource-version": flagValue, "list": flagBool, "local": flagBool,
		}),
		shorts:     commonShorts,
		positional: resourcesAndPairs,
	}
	setFlags = flags(commonFlags, selectorFlags, map[string]flagKind{"local": flagBool})
)

// kubectlGrantable are the kubectl verbs a grant can cover: those whose
// every flag hopper knows, so it can read every resource the step names.
// A flag not listed for its verb, such as -f, --raw, -A or -k, sends the
// step to Ben.
var kubectlGrantable = map[string]kubectlSpec{
	"scale": {
		flags: flags(commonFlags, selectorFlags, map[string]flagKind{
			"replicas": flagValue, "current-replicas": flagValue, "resource-version": flagValue, "timeout": flagValue,
		}),
		shorts: commonShorts,
	},
	"delete": {
		flags: flags(commonFlags, selectorFlags, map[string]flagKind{
			"grace-period": flagValue, "now": flagBool, "force": flagBool, "wait": flagBool, "timeout": flagValue,
			"cascade": flagOptional, "ignore-not-found": flagBool,
		}),
		shorts: commonShorts,
	},
	"patch": {
		flags: flags(commonFlags, map[string]flagKind{
			"patch": flagValue, "type": flagValue, "local": flagBool, "subresource": flagValue,
		}),
		shorts: map[byte]string{'o': "output", 'p': "patch"},
	},
	"label":    labelSpec,
	"annotate": labelSpec,
	"taint": {
		flags:      flags(commonFlags, selectorFlags, map[string]flagKind{"overwrite": flagBool}),
		shorts:     commonShorts,
		positional: resourcesAndTaints,
	},
	"rollout restart": rolloutSpec,
	"rollout undo":    rolloutSpec,
	"rollout pause":   rolloutSpec,
	"rollout resume":  rolloutSpec,
	"rollout status":  rolloutSpec,
	"rollout history": rolloutSpec,
	"set image":       {flags: setFlags, shorts: commonShorts, positional: resourcesAndPairs},
	"set env": {
		flags: flags(setFlags, map[string]flagKind{
			"containers": flagValue, "env": flagValue, "overwrite": flagBool, "keys": flagValue,
			"list": flagBool, "resolve": flagBool, "prefix": flagValue,
		}),
		shorts:     map[byte]string{'o': "output", 'l': "selector", 'c': "containers", 'e': "env"},
		positional: resourcesAndPairs,
	},
	"set resources": {
		flags:      flags(setFlags, map[string]flagKind{"containers": flagValue, "limits": flagValue, "requests": flagValue}),
		shorts:     map[byte]string{'o': "output", 'l': "selector", 'c': "containers"},
		positional: resourcesAndPairs,
	},
	"cordon":   {flags: flags(commonFlags, map[string]flagKind{"selector": flagValue}), shorts: commonShorts, positional: nodeNames},
	"uncordon": {flags: flags(commonFlags, map[string]flagKind{"selector": flagValue}), shorts: commonShorts, positional: nodeNames},
	"drain": {
		flags: flags(commonFlags, map[string]flagKind{
			"selector": flagValue, "pod-selector": flagValue, "ignore-daemonsets": flagBool, "delete-emptydir-data": flagBool,
			"force": flagBool, "grace-period": flagValue, "timeout": flagValue, "disable-eviction": flagBool,
			"skip-wait-for-delete-timeout": flagValue, "chunk-size": flagValue,
		}),
		shorts:     commonShorts,
		positional: nodeNames,
	},
}

// GrantableKubectlVerbs lists the verbs a kubectl grant can name.
func GrantableKubectlVerbs() []string {
	verbs := map[string]bool{}
	for v := range kubectlGrantable {
		verbs[v] = true
		if group, _, ok := strings.Cut(v, " "); ok {
			verbs[group] = true
		}
	}
	return slices.Sorted(maps.Keys(verbs))
}

func kubectlVerbGrantable(verb string) bool {
	return slices.Contains(GrantableKubectlVerbs(), verb)
}

var resourceName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)

// ParseKubectlCall reads a kubectl step's verb and every resource it names,
// or says why it cannot: the verb is not grantable, a flag is unknown for
// it, or an argument is not plainly a resource.
func ParseKubectlCall(args Args) (KubectlCall, error) {
	if len(args) == 0 {
		return KubectlCall{}, errors.New("the step has no command")
	}
	verb, rest := args[0], args[1:]
	if kubectlGroups[verb] {
		if len(rest) == 0 {
			return KubectlCall{}, fmt.Errorf("kubectl %s needs its subcommand next", verb)
		}
		verb, rest = verb+" "+rest[0], rest[1:]
	}
	spec, ok := kubectlGrantable[verb]
	if !ok {
		return KubectlCall{}, fmt.Errorf("kubectl %q is not a verb a grant covers", verb)
	}
	pos, selects, err := spec.split(rest)
	if err != nil {
		return KubectlCall{}, err
	}
	resources, err := spec.resources(pos)
	if err != nil {
		return KubectlCall{}, err
	}
	return KubectlCall{Verb: verb, Resources: resources, Selects: selects}, nil
}

// split separates flags from positional arguments as kubectl's flag parser
// does, refusing any flag the verb does not list, and reports whether a
// flag picks objects by selector or --all.
func (s kubectlSpec) split(args Args) ([]string, bool, error) {
	var (
		pos     []string
		selects bool
	)
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			return append(pos, args[i+1:]...), selects, nil
		}
		name, value, hasValue, isFlag, err := s.flag(arg)
		if err != nil {
			return nil, false, err
		}
		if !isFlag {
			pos = append(pos, arg)
			continue
		}
		if _, ok := selectorFlags[name]; ok && !(s.flags[name] == flagBool && hasValue && value == "false") {
			selects = true
		}
		switch s.flags[name] {
		case flagBool:
			if hasValue && value != "true" && value != "false" {
				return nil, false, fmt.Errorf("--%s takes true or false, not %q", name, value)
			}
		case flagValue:
			if !hasValue {
				if i+1 == len(args) {
					return nil, false, fmt.Errorf("--%s needs a value", name)
				}
				i++
				value = args[i]
			}
			if name == "output" && !kubectlOutputs[value] {
				return nil, false, fmt.Errorf("-o %q: a grant covers only -o name, json, yaml or wide, since a template can read a file", value)
			}
		}
	}
	return pos, selects, nil
}

var kubectlOutputs = map[string]bool{"name": true, "json": true, "yaml": true, "wide": true}

func (s kubectlSpec) flag(arg string) (name, value string, hasValue, isFlag bool, err error) {
	switch {
	case strings.HasPrefix(arg, "--"):
		name, value, hasValue = strings.Cut(arg[2:], "=")
		name = strings.ReplaceAll(name, "_", "-")
	case len(arg) > 1 && arg[0] == '-':
		if len(arg) > 2 && arg[2] != '=' {
			return "", "", false, true, fmt.Errorf("%q: give each short flag on its own, with its value as the next argument", arg)
		}
		long, ok := s.shorts[arg[1]]
		if !ok {
			return "", "", false, true, fmt.Errorf("-%c is not a flag hopper knows for this verb", arg[1])
		}
		name = long
		if len(arg) > 2 {
			value, hasValue = arg[3:], true
		}
	default:
		return "", "", false, false, nil
	}
	if _, ok := s.flags[name]; !ok {
		return "", "", false, true, fmt.Errorf("--%s is not a flag hopper knows for this verb", name)
	}
	return name, value, hasValue, true, nil
}

func (s kubectlSpec) resources(pos []string) ([]Resource, error) {
	if s.positional == nodeNames {
		return nodes(pos)
	}
	var words []string
	for _, arg := range pos {
		if s.isPair(arg) {
			continue
		}
		words = append(words, arg)
	}
	if len(words) == 0 {
		return nil, errors.New("the step names no resource")
	}
	if slices.ContainsFunc(words, func(w string) bool { return strings.Contains(w, "/") }) {
		return slashResources(words)
	}
	return typedResources(words[0], words[1:])
}

// isPair reads an argument as kubectl does for the verb: a label, env or
// taint rather than a resource.
func (s kubectlSpec) isPair(arg string) bool {
	switch s.positional {
	case resourcesAndPairs:
		return strings.Contains(arg, "=") || strings.HasSuffix(arg, "-")
	case resourcesAndTaints:
		return strings.ContainsAny(arg, "=:") || strings.HasSuffix(arg, "-")
	}
	return false
}

func nodes(names []string) ([]Resource, error) {
	if len(names) == 0 {
		return []Resource{{Kind: "node"}}, nil
	}
	resources := make([]Resource, 0, len(names))
	for _, n := range names {
		if !resourceName.MatchString(n) {
			return nil, fmt.Errorf("%q is not a node name", n)
		}
		resources = append(resources, Resource{Kind: "node", Name: n})
	}
	return resources, nil
}

func slashResources(words []string) ([]Resource, error) {
	resources := make([]Resource, 0, len(words))
	for _, w := range words {
		kind, name, ok := strings.Cut(w, "/")
		if !ok {
			return nil, fmt.Errorf("%q: once one resource is TYPE/NAME, every one must be", w)
		}
		r, err := resource(kind, name)
		if err != nil {
			return nil, err
		}
		resources = append(resources, r)
	}
	return resources, nil
}

func typedResources(types string, names []string) ([]Resource, error) {
	var resources []Resource
	for kind := range strings.SplitSeq(types, ",") {
		if len(names) == 0 {
			r, err := resource(kind, "")
			if err != nil {
				return nil, err
			}
			resources = append(resources, r)
		}
		for _, name := range names {
			r, err := resource(kind, name)
			if err != nil {
				return nil, err
			}
			resources = append(resources, r)
		}
	}
	return resources, nil
}

func resource(kind, name string) (Resource, error) {
	kind = strings.ToLower(kind)
	if !kubectlWord.MatchString(kind) {
		return Resource{}, fmt.Errorf("%q is not a resource kind", kind)
	}
	if name != "" && !resourceName.MatchString(name) {
		return Resource{}, fmt.Errorf("%q is not a resource name", name)
	}
	return Resource{Kind: CanonicalKind(kind), Name: name}, nil
}

// kindNames maps each kind hopper knows to the names kubectl accepts for it:
// singular, plural, short name and group-qualified forms. A kind not here is
// unknown, so hopper cannot prove it lives in a namespace.
var kindNames = map[string][]string{
	"deployment":              {"deploy", "deployments", "deployment.apps", "deployments.apps"},
	"statefulset":             {"sts", "statefulsets", "statefulset.apps", "statefulsets.apps"},
	"daemonset":               {"ds", "daemonsets", "daemonset.apps", "daemonsets.apps"},
	"replicaset":              {"rs", "replicasets", "replicaset.apps", "replicasets.apps"},
	"replicationcontroller":   {"rc", "replicationcontrollers"},
	"pod":                     {"po", "pods"},
	"service":                 {"svc", "services"},
	"configmap":               {"cm", "configmaps"},
	"secret":                  {"secrets"},
	"serviceaccount":          {"sa", "serviceaccounts"},
	"horizontalpodautoscaler": {"hpa", "horizontalpodautoscalers", "horizontalpodautoscaler.autoscaling", "horizontalpodautoscalers.autoscaling"},
	"poddisruptionbudget":     {"pdb", "poddisruptionbudgets", "poddisruptionbudget.policy", "poddisruptionbudgets.policy"},
	"job":                     {"jobs", "job.batch", "jobs.batch"},
	"cronjob":                 {"cj", "cronjobs", "cronjob.batch", "cronjobs.batch"},
	"ingress":                 {"ing", "ingresses", "ingress.networking.k8s.io", "ingresses.networking.k8s.io"},
	"networkpolicy":           {"netpol", "networkpolicies"},
	"role":                    {"roles"},
	"rolebinding":             {"rolebindings"},
	"persistentvolumeclaim":   {"pvc", "persistentvolumeclaims"},
	"endpoints":               {"ep"},
	"lease":                   {"leases"},
	"limitrange":              {"limits", "limitranges"},
	"resourcequota":           {"quota", "resourcequotas"},

	"node":                           {"no", "nodes"},
	"namespace":                      {"ns", "namespaces"},
	"persistentvolume":               {"pv", "persistentvolumes"},
	"clusterrole":                    {"clusterroles"},
	"clusterrolebinding":             {"clusterrolebindings"},
	"customresourcedefinition":       {"crd", "crds", "customresourcedefinitions"},
	"storageclass":                   {"sc", "storageclasses"},
	"priorityclass":                  {"pc", "priorityclasses"},
	"ingressclass":                   {"ingressclasses"},
	"mutatingwebhookconfiguration":   {"mutatingwebhookconfigurations"},
	"validatingwebhookconfiguration": {"validatingwebhookconfigurations"},
	"apiservice":                     {"apiservices"},
	"runtimeclass":                   {"runtimeclasses"},
	"csidriver":                      {"csidrivers"},
	"csinode":                        {"csinodes"},
	"volumeattachment":               {"volumeattachments"},
	"certificatesigningrequest":      {"csr", "certificatesigningrequests"},
}

var clusterKinds = map[string]bool{
	"node": true, "namespace": true, "persistentvolume": true, "clusterrole": true, "clusterrolebinding": true,
	"customresourcedefinition": true, "storageclass": true, "priorityclass": true, "ingressclass": true,
	"mutatingwebhookconfiguration": true, "validatingwebhookconfiguration": true, "apiservice": true,
	"runtimeclass": true, "csidriver": true, "csinode": true, "volumeattachment": true, "certificatesigningrequest": true,
}

var kindAliases = func() map[string]string {
	aliases := map[string]string{}
	for kind, names := range kindNames {
		aliases[kind] = kind
		for _, n := range names {
			aliases[n] = kind
		}
	}
	return aliases
}()

// CanonicalKind is the kind's singular name if hopper knows it, otherwise the
// name as given, lower-cased.
func CanonicalKind(k string) string {
	k = strings.ToLower(k)
	if c, ok := kindAliases[k]; ok {
		return c
	}
	return k
}

// ScopeOf says whether a kind lives in a namespace, is cluster-wide, or is
// unknown to hopper.
func ScopeOf(kind string) KindScope {
	c, ok := kindAliases[strings.ToLower(kind)]
	switch {
	case !ok:
		return KindUnknown
	case clusterKinds[c]:
		return KindCluster
	}
	return KindNamespaced
}
