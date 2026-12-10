package run

import (
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
)

// awsFlag is one option an aws operation takes. A flag with no value is a
// switch; one with a value must match it, so no value can carry JSON,
// shorthand structure, escapes or a path.
type awsFlag struct {
	value *regexp.Regexp
}

var (
	awsName      = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$`)
	awsNameOrARN = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_.-]{0,254}|arn:aws[a-z-]*:[a-z0-9-]+:[a-z0-9-]*:[0-9]{12}:[A-Za-z0-9_./:-]{1,512})$`)
	// awsTaskDefinition is a family, family:revision, or an ARN.
	awsTaskDefinition = regexp.MustCompile(`^([A-Za-z0-9][A-Za-z0-9_-]{0,254}(:[0-9]{1,10})?|arn:aws[a-z-]*:ecs:[a-z0-9-]+:[0-9]{12}:task-definition/[A-Za-z0-9_-]{1,255}(:[0-9]{1,10})?)$`)
	awsCount          = regexp.MustCompile(`^[0-9]{1,6}$`)
	awsSQSURL         = regexp.MustCompile(`^https://sqs\.[a-z0-9-]+\.amazonaws\.com/[0-9]{12}/[A-Za-z0-9_-]{1,80}(\.fifo)?$`)
	awsAMIVersion     = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	awsSwitch         = awsFlag{}
)

func valued(pattern *regexp.Regexp) awsFlag { return awsFlag{value: pattern} }

// awsGrantable are the aws operations a grant can cover, each with every
// option it may take. Anything else, including --cli-input-json, a
// positional argument or an option not listed, sends the step to Ben. Add
// an operation here only if none of its listed options can name another
// account's resource or a local file.
var awsGrantable = map[string]map[string]awsFlag{
	"ecs update-service": {
		"cluster": valued(awsNameOrARN), "service": valued(awsNameOrARN), "task-definition": valued(awsTaskDefinition),
		"desired-count": valued(awsCount), "force-new-deployment": awsSwitch, "no-force-new-deployment": awsSwitch,
	},
	"autoscaling set-desired-capacity": {
		"auto-scaling-group-name": valued(awsName), "desired-capacity": valued(awsCount),
		"honor-cooldown": awsSwitch, "no-honor-cooldown": awsSwitch,
	},
	"autoscaling update-auto-scaling-group": {
		"auto-scaling-group-name": valued(awsName), "min-size": valued(awsCount), "max-size": valued(awsCount),
		"desired-capacity": valued(awsCount),
	},
	"eks update-nodegroup-version": {
		"cluster-name": valued(awsName), "nodegroup-name": valued(awsName), "release-version": valued(awsAMIVersion),
		"kubernetes-version": valued(awsAMIVersion), "force": awsSwitch, "no-force": awsSwitch,
	},
	"sqs purge-queue": {"queue-url": valued(awsSQSURL)},
}

// awsOutputFlags shape only what the CLI prints, so every operation takes them.
var awsOutputFlags = map[string]awsFlag{
	"output":       valued(regexp.MustCompile(`^(json|text|table|yaml|yaml-stream)$`)),
	"query":        valued(regexp.MustCompile(`^[ -~]{1,1000}$`)),
	"no-cli-pager": awsSwitch,
}

// GrantableAWSOperations lists the service:operation pairs a grant can cover.
func GrantableAWSOperations() []string {
	ops := make([]string, 0, len(awsGrantable))
	for op := range maps.Keys(awsGrantable) {
		ops = append(ops, strings.Replace(op, " ", ":", 1))
	}
	slices.Sort(ops)
	return ops
}

// awsVerbOperations is the operations a grant can cover that a grant verb,
// such as eks:update-*, matches.
func awsVerbOperations(verb string) []string {
	var ops []string
	for _, op := range GrantableAWSOperations() {
		service, operation, _ := strings.Cut(op, ":")
		if AWSVerbMatches(verb, service, operation) {
			ops = append(ops, operation)
		}
	}
	return ops
}

// AWSVerbMatches reports whether a grant verb covers service:operation; the
// verb's operation may end in *.
func AWSVerbMatches(verb, service, operation string) bool {
	s, op, _ := strings.Cut(verb, ":")
	if s != service {
		return false
	}
	if prefix, wild := strings.CutSuffix(op, "*"); wild {
		return strings.HasPrefix(operation, prefix)
	}
	return op == operation
}

var digitRuns = regexp.MustCompile(`[0-9]+`)

// CheckAWSCall refuses an aws step a grant cannot prove stays in account
// and region: an operation not on the list, an option it does not take, a
// value of the wrong shape, a value naming another account, or an ARN in a
// region other than the one the step runs in. An ARN of a global service,
// with no region, is left to the account check.
func CheckAWSCall(args Args, account, region string) error {
	if len(args) < 2 {
		return errors.New("the step has no service and operation")
	}
	op := args[0] + " " + args[1]
	flags, ok := awsGrantable[op]
	if !ok {
		return fmt.Errorf("aws %s is not an operation a grant covers", op)
	}
	rest := args[2:]
	for i := 0; i < len(rest); i++ {
		name, value, hasValue := strings.Cut(strings.TrimPrefix(rest[i], "--"), "=")
		if !strings.HasPrefix(rest[i], "--") {
			return fmt.Errorf("%q: aws %s takes no positional argument", rest[i], op)
		}
		f, ok := flags[name]
		if !ok {
			f, ok = awsOutputFlags[name]
		}
		if !ok {
			return fmt.Errorf("--%s is not an option hopper knows for aws %s", name, op)
		}
		if f.value == nil {
			if hasValue {
				return fmt.Errorf("--%s takes no value", name)
			}
			continue
		}
		if !hasValue {
			if i+1 == len(rest) || strings.HasPrefix(rest[i+1], "-") {
				return fmt.Errorf("--%s needs a value", name)
			}
			i++
			value = rest[i]
		}
		if !f.value.MatchString(value) {
			return fmt.Errorf("--%s %q is not a plain value of the shape hopper expects", name, value)
		}
		if _, output := awsOutputFlags[name]; output {
			continue
		}
		if arn := strings.Split(value, ":"); arn[0] == "arn" && len(arn) > 3 && arn[3] != "" && arn[3] != region {
			return fmt.Errorf("--%s %q is in region %q, not %s where the step runs", name, value, arn[3], region)
		}
		for _, n := range digitRuns.FindAllString(value, -1) {
			if len(n) == 12 && n != account {
				return fmt.Errorf("--%s %q names account %s, not %s", name, value, n, account)
			}
		}
	}
	return nil
}
