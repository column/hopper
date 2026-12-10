package pci

import (
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"time"
)

// kubectlNeverCommands run code or open a tunnel into the CDE (B7).
var kubectlNeverCommands = map[string]bool{
	"exec": true, "cp": true, "port-forward": true, "attach": true, "debug": true, "proxy": true, "run": true,
}

// infraNamespaces hold no card workloads, so their logs are allowed (A10).
// Logs anywhere else may be a card workload's (A11, B11).
var infraNamespaces = map[string]bool{
	"kube-system": true, "karpenter": true, "tailscale": true, "datadog": true, "ratelimit": true,
}

// viewKinds are the kinds A8 allows, spelled exactly as written there or as
// kubectl's full singular and plural names. Short names asks, since hopper
// does not expand them.
var viewKinds = map[string]bool{
	"node": true, "nodes": true, "namespace": true, "namespaces": true, "pod": true, "pods": true,
	"deployment": true, "deployments": true, "replicaset": true, "replicasets": true,
	"statefulset": true, "statefulsets": true, "daemonset": true, "daemonsets": true,
	"job": true, "jobs": true, "cronjob": true, "cronjobs": true, "service": true, "services": true,
	"endpoints": true, "endpointslice": true, "endpointslices": true, "ingress": true, "ingresses": true,
	"horizontalpodautoscaler": true, "horizontalpodautoscalers": true, "hpa": true,
	"poddisruptionbudget": true, "poddisruptionbudgets": true, "pdb": true, "event": true, "events": true,
	"serviceaccount": true, "serviceaccounts": true, "networkpolicy": true, "networkpolicies": true,
	"persistentvolume": true, "persistentvolumes": true, "pv": true,
	"persistentvolumeclaim": true, "persistentvolumeclaims": true, "pvc": true,
	"nodeclaim": true, "nodeclaims": true, "nodepool": true, "nodepools": true,
}

// configMapKinds are ruled ask (A9): CDE ConfigMaps can hold endpoints and,
// wrongly, secrets.
var configMapKinds = map[string]bool{"configmap": true, "configmaps": true, "cm": true}

var (
	rolloutKinds = map[string]bool{
		"deployment": true, "deployments": true, "daemonset": true, "daemonsets": true, "statefulset": true, "statefulsets": true,
	}
	topKinds   = map[string]bool{"node": true, "nodes": true, "pod": true, "pods": true}
	objectName = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	fieldPath  = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*$`)
	// outputs are the -o values a read may use. A template or jsonpath can
	// read a file on the laptop and print it.
	outputs = map[string]bool{"name": true, "json": true, "yaml": true, "wide": true}
)

func classifyKubectl(namespace string, args []string) Verdict {
	if len(args) == 0 {
		return ask("a kubectl step names its command first")
	}
	lower := make([]string, len(args))
	for i, a := range args {
		lower[i] = strings.ToLower(a)
	}
	if v, never := kubectlNever(namespace, lower); never {
		return v
	}
	command := args[0]
	if command == "logs" {
		return classifyLogs(args[1:])
	}
	verb, rest := command, args[1:]
	if (command == "rollout" || command == "auth") && len(rest) > 0 {
		verb, rest = command+" "+rest[0], rest[1:]
	}
	spec, ok := viewSpecs[verb]
	if !ok {
		return ask(fmt.Sprintf("kubectl %s is not on the allow table; every write and every other command asks", verb))
	}
	pos, why := spec.split(rest)
	if why != "" {
		return Verdict{Ask, "A8", why}
	}
	if why := spec.positional(pos); why != "" {
		row := "A8"
		if why == configMapAsk {
			row = "A9"
		}
		return Verdict{Ask, row, why}
	}
	if verb == "rollout status" && !boundedRollout(rest) {
		return Verdict{Ask, "A8", fmt.Sprintf("rollout status watches with no end; a read without a card needs --watch=false or --timeout up to %s", maxWatch)}
	}
	return Verdict{Allow, "A8", fmt.Sprintf("kubectl %s: Kubernetes view", verb)}
}

// kubectlNever applies Table B to every argument, in any spelling.
func kubectlNever(namespace string, args []string) (Verdict, bool) {
	command := args[0]
	if kubectlNeverCommands[command] {
		return Verdict{Never, "B7", fmt.Sprintf("kubectl %s runs code or opens a tunnel into the CDE", command)}, true
	}
	for _, a := range args {
		if a == "--raw" || strings.HasPrefix(a, "--raw=") {
			return Verdict{Never, "B6", "--raw reads any API path, past kind matching"}, true
		}
	}
	if command == "create" && slices.Contains(args[1:], "token") {
		return Verdict{Never, "B8", "kubectl create token mints a live service-account credential"}, true
	}
	if command != "logs" && slices.ContainsFunc(args[1:], namesManifest) {
		return Verdict{Never, "B6", "a manifest or kustomization hides which kinds it names, so it could read secrets"}, true
	}
	if command == "cluster-info" && slices.Contains(args[1:], "dump") {
		return Verdict{Never, "B6", "cluster-info dump prints every object, secrets included"}, true
	}
	if command != "explain" && !(command == "auth" && len(args) > 1 && args[1] == "can-i") {
		for _, a := range args[1:] {
			if namesSecret(a) {
				return Verdict{Never, "B6", fmt.Sprintf("%q names secrets, whose values never leave PCI", a)}, true
			}
		}
	}
	if command == "logs" && slices.ContainsFunc(args[1:], setsNamespace) {
		return Verdict{Never, "A11", "logs in a namespace other than the target's may be a card workload's"}, true
	}
	if command == "logs" && !infraNamespaces[namespace] {
		where := "the context's default namespace"
		if namespace != "" {
			where = "namespace " + namespace
		}
		return Verdict{Never, "A11", fmt.Sprintf("logs in %s may be a card workload's, which can carry card data; only %s are read",
			where, strings.Join(slices.Sorted(maps.Keys(infraNamespaces)), ", "))}, true
	}
	return Verdict{}, false
}

// namesSecret reports whether an argument names the secret kind in any
// spelling: secret, secrets, secrets.v1, deploy,secret or secret/x.
func namesSecret(arg string) bool {
	for _, part := range strings.FieldsFunc(arg, func(r rune) bool { return r == ',' || r == '/' || r == '=' }) {
		kind, _, _ := strings.Cut(part, ".")
		if kind == "secret" || kind == "secrets" {
			return true
		}
	}
	return false
}

func classifyLogs(args []string) Verdict {
	pos, why := logsSpec.split(args)
	if why != "" {
		return Verdict{Ask, "A10", why}
	}
	if len(pos) == 0 || len(pos) > 2 {
		return Verdict{Ask, "A10", "kubectl logs names one pod or TYPE/NAME, and optionally a container"}
	}
	for _, p := range pos {
		kind, name, slash := strings.Cut(p, "/")
		if !slash {
			name = kind
		}
		if !objectName.MatchString(name) || slash && !objectName.MatchString(kind) {
			return Verdict{Ask, "A10", fmt.Sprintf("%q is not a plain name", p)}
		}
	}
	return Verdict{Allow, "A10", "logs in an infrastructure namespace, which runs no card workload"}
}

const configMapAsk = "ConfigMaps ask each time (A9): CDE ConfigMaps can hold endpoints and, wrongly, secrets"

// setsNamespace reports whether an argument picks a namespace other than
// the target's.
func setsNamespace(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	return name == "--namespace" || name == "--all-namespaces" || clusterHas(arg, "na")
}

// namesManifest reports whether an argument is -f or -k in any spelling,
// which names objects by file, directory or URL instead of by kind. For
// kubectl logs, -f is --follow instead.
func namesManifest(arg string) bool {
	name, _, _ := strings.Cut(arg, "=")
	switch {
	case name == "--filename" || name == "--kustomize":
		return true
	case strings.HasPrefix(arg, "--"):
		return false
	}
	return clusterHas(arg, "fk")
}

// valueShorts are the short flags of the commands hopper classes that take
// a value, lower-cased: in a cluster, the rest of it after one is that
// value.
const valueShorts = "olncsfk"

// clusterHas reports whether a single-dash argument sets any of letters, as
// kubectl reads -Af as -A -f. It reads letters until = or one that takes a
// value; a letter it does not know is taken as a flag, so it reads on.
func clusterHas(arg, letters string) bool {
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return false
	}
	for _, c := range arg[1:] {
		switch {
		case strings.ContainsRune(letters, c):
			return true
		case c == '=' || strings.ContainsRune(valueShorts, c):
			return false
		}
	}
	return false
}

// maxWatch bounds how long a read without a card may wait.
const maxWatch = 10 * time.Minute

// boundedRollout reports whether rollout status ends by itself: --watch=false,
// or a --timeout from 1s to maxWatch. kubectl's default is to watch forever,
// and the last of a repeated flag wins.
func boundedRollout(args []string) bool {
	watch, timeout := true, ""
	for i, a := range args {
		name, value, hasValue := strings.Cut(a, "=")
		switch name {
		case "--watch", "-w":
			watch = !hasValue || value != "false"
		case "--timeout":
			if !hasValue && i+1 < len(args) {
				value = args[i+1]
			}
			timeout = value
		}
	}
	return !watch || boundedTimeout(timeout)
}

func boundedTimeout(v string) bool {
	d, err := time.ParseDuration(v)
	return err == nil && d >= time.Second && d <= maxWatch
}
