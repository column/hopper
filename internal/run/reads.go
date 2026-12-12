package run

import (
	"errors"
	"fmt"
	"strings"
)

// planReadKubectl are the kubectl verbs a plan's ticket runs with no card.
// Each only reads from the cluster. cluster-info is left out, since its
// dump writes local files.
var planReadKubectl = map[string]bool{
	"get": true, "describe": true, "logs": true, "top": true, "events": true, "explain": true,
	"api-resources": true, "api-versions": true, "version": true,
	"rollout status": true, "rollout history": true, "auth can-i": true, "auth whoami": true,
}

// planReadSecretWords mark an aws operation that hands back a secret or a
// credential, which the devbox is denied on purpose even as a read.
// So do those that write what they fetch to a local file, such as s3api
// get-object.
var planReadSecretWords = []string{
	"secret", "password", "token", "credential", "login", "decrypt", "key-pair", "presign",
	"get-object", "get-job-output", "get-media", "get-clip", "get-snapshot-block",
}

// planReadAWSFlags are options that read a local file, print the request's
// credentials or decrypt a value, so a step with one is never a plan read.
var planReadAWSFlags = map[string]bool{
	"cli-input-json": true, "cli-input-yaml": true, "ca-bundle": true, "debug": true, "with-decryption": true,
}

// planReadKubectlFlags read a local file or make a raw API call. Any
// argument with "file" in it, such as --filename or -o go-template-file=,
// is refused as well.
var planReadKubectlFlags = map[string]bool{
	"kustomize": true, "raw": true, "recursive": true,
}

// PlanRead reports whether a step only reads, so that a ticket of a plan Ben
// approved may run it on the laptop or the bastion with no card (D-3). It
// reads the step's own arguments and nothing the daemon says about them. A
// step it cannot prove reads, such as a script, an http call, gh, depot or
// any terraform step, is not one; the error says why.
func PlanRead(site Site, s Step, cmd Command) error {
	if site != SiteLaptop && site != SiteBastion {
		return fmt.Errorf("site %s is never run without a card", site)
	}
	for _, arg := range s.Args {
		if captureRef.MatchString(arg) {
			return fmt.Errorf("%q is filled from an earlier step's output, which hopper cannot read ahead", arg)
		}
	}
	switch s.Tool {
	case ToolAWS:
		return awsPlanRead(s.Args)
	case ToolKubectl:
		return kubectlPlanRead(s.Args, cmd.Action)
	case ToolTerraform:
		return errors.New("a terraform step is never run without a card: even a plan runs the commit's data sources and providers with the bastion's roles")
	}
	return fmt.Errorf("a %s step is never run without a card", s.Tool)
}

func awsPlanRead(args Args) error {
	if len(args) < 2 {
		return errors.New("the step has no service and operation")
	}
	op := args[1]
	if !awsReadOnly(op) {
		return fmt.Errorf("aws %s %s is not a describe, list or get", args[0], op)
	}
	for _, word := range planReadSecretWords {
		if strings.Contains(args[0], word) || strings.Contains(op, word) {
			return fmt.Errorf("aws %s %s may hand back a secret or a credential, or write a local file", args[0], op)
		}
	}
	for i := 2; i < len(args); i++ {
		arg := args[i]
		if strings.Contains(arg, "file://") || strings.Contains(arg, "fileb://") {
			return fmt.Errorf("%q reads a local file", arg)
		}
		name, ok := longFlagName(arg)
		if !ok {
			if i == 2 || !strings.HasPrefix(args[i-1], "--") || strings.Contains(args[i-1], "=") {
				return fmt.Errorf("%q is a positional argument, which may name a local file", arg)
			}
			continue
		}
		if flag, ok := awsFlagAbbreviates(name); ok {
			return fmt.Errorf("--%s is never part of a plan read", flag)
		}
	}
	return nil
}

// awsFlagAbbreviates is the refused option that name is, or abbreviates:
// the aws CLI takes any unambiguous prefix of an option, so --with-d is
// --with-decryption. Any prefix counts, ambiguous or not.
func awsFlagAbbreviates(name string) (string, bool) {
	for flag := range planReadAWSFlags {
		if strings.HasPrefix(flag, name) {
			return flag, true
		}
	}
	return "", false
}

func kubectlPlanRead(args Args, action Action) error {
	if !planReadKubectl[action.Verb] {
		return fmt.Errorf("kubectl %s is not a read", action.Verb)
	}
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if strings.Contains(lower, "secret") {
			return fmt.Errorf("%q may read a secret", arg)
		}
		if strings.Contains(lower, "file") {
			return fmt.Errorf("%q may read a local file", arg)
		}
		if name, ok := longFlagName(arg); ok && planReadKubectlFlags[name] {
			return fmt.Errorf("--%s is never part of a plan read", name)
		}
		if shortFlags(arg, "fkR") {
			return fmt.Errorf("%q reads a local file", arg)
		}
	}
	return nil
}

// shortFlags reports whether arg is a cluster of short flags with any of
// letters in it.
func shortFlags(arg, letters string) bool {
	if len(arg) < 2 || arg[0] != '-' || arg[1] == '-' {
		return false
	}
	return strings.ContainsAny(arg[1:], letters)
}
