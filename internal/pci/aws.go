package pci

import (
	"fmt"
	"strings"
)

// awsRow is one row of a table: a service and the operations it covers,
// each exact or a prefix ending in *, less any it excepts.
type awsRow struct {
	id      string
	service string
	ops     []string
	except  []string
	reason  string
}

// awsNever is Table B for aws. A step matching a row is refused when the
// run is composed and again on the laptop, whatever its other arguments.
var awsNever = []awsRow{
	{"B1", "secretsmanager", []string{"get-secret-value", "batch-get-secret-value"}, nil, "it returns secret values"},
	{"B1", "ssm", []string{"get-parameter*"}, nil, "it returns parameter values, which hold secrets"},
	{"B2", "kms", []string{"decrypt", "re-encrypt", "generate-data-key*", "sign"}, nil, "it decrypts or uses key material"},
	{"B2", "payment-cryptography-data", []string{"*"}, nil, "it operates on card data and keys"},
	{"B2", "payment-cryptography", []string{"export-key", "get-parameters-for-*"}, nil, "it exports key material"},
	{"B3", "s3", []string{"cp", "sync", "ls", "mv", "presign"}, nil, "it reads object contents or names, such as state, disputes and network files"},
	{"B3", "s3api", []string{"get-object*", "select-object-content", "list-object*"}, nil, "it reads object contents or names"},
	{"B4", "logs", []string{
		"get-log-events", "filter-log-events", "get-log-record", "get-log-object", "start-query", "get-query-results", "tail",
		"start-live-tail",
	}, nil,
		"log lines hold card DB audit logs and bastion recordings"},
	{"B4", "rds", []string{"download-db-log-file-portion"}, nil, "database logs hold SQL and data"},
	{"B5", "rds-data", []string{"*"}, nil, "it reads stored data"},
	{"B5", "rds", []string{"generate-db-auth-token"}, nil, "it mints a database credential"},
	{"B5", "pi", []string{"describe-dimension-keys", "get-resource-metrics"}, nil, "it returns SQL text"},
	{"B5", "dynamodb", []string{"get-item", "batch-get-item", "scan", "query", "execute-statement", "batch-execute-statement", "execute-transaction"}, nil,
		"it reads stored data"},
	{"B8", "ecr", []string{"get-login-password", "get-login", "get-authorization-token"}, nil, "its output is a live credential"},
	{"B8", "eks", []string{"get-token"}, nil, "its output is a live credential"},
	{"B8", "sts", []string{"assume-role*", "get-session-token", "get-federation-token"}, nil, "its output is a live credential"},
	{"B8", "sso", []string{"get-role-credentials"}, nil, "its output is a live credential"},
	{"B8", "ec2", []string{"get-password-data"}, nil, "its output is a live credential"},
	{"B8", "ssm", []string{"start-session", "get-command-invocation"}, nil, "it opens a shell or returns a command's output"},
	{"B9", "ec2", []string{"describe-instance-attribute", "get-console-output", "get-console-screenshot", "get-launch-template-data"}, nil,
		"user data and console text carry secrets"},
	{"B9", "lambda", []string{"get-function", "get-function-configuration"}, nil, "function code and environment carry secrets"},
	{"B9", "autoscaling", []string{"describe-launch-configurations"}, nil, "launch configurations carry user data, which can hold secrets"},
	{"B9", "ec2", []string{"describe-spot-fleet-requests", "describe-spot-instance-requests"}, nil,
		"spot launch specifications carry user data, which can hold secrets"},
	{"B8", "ec2", []string{"describe-vpn-connections"}, nil, "VPN connections carry the tunnels' pre-shared keys"},
	{"B10", "ec2", []string{"describe-launch-template-versions"}, nil, "launch templates carry user data, which can hold secrets"},
	{"B10", "ecs", []string{"describe-task-definition"}, nil, "task definitions carry environment variables, which can hold secrets"},
	{"B10", "cloudformation", []string{"describe-stacks", "get-template"}, nil, "stack parameters and templates can hold secrets"},
	{"B12", "wafv2", []string{"get-sampled-requests"}, nil, "it returns live card-API requests"},
}

// awsAllow is Table A's clear rows for aws. Each operation is named: a
// describe family can hide one that returns user data or a key, so a new
// operation asks until it is added here.
var awsAllow = []awsRow{
	{"A1", "sts", []string{"get-caller-identity"}, nil, "identity only"},
	{"A2", "eks", []string{
		"list-*", "describe-cluster", "describe-nodegroup", "describe-addon", "describe-addon-versions", "describe-update",
		"describe-fargate-profile", "describe-access-entry", "describe-pod-identity-association",
	}, nil, "control-plane metadata"},
	{"A3", "ec2", []string{
		"describe-instances", "describe-instance-status", "describe-instance-types", "describe-volumes", "describe-volume-status",
		"describe-snapshots", "describe-images", "describe-vpcs", "describe-subnets", "describe-security-groups",
		"describe-security-group-rules", "describe-route-tables", "describe-network-interfaces", "describe-network-acls",
		"describe-nat-gateways", "describe-internet-gateways", "describe-vpc-endpoints", "describe-vpc-peering-connections",
		"describe-transit-gateways", "describe-transit-gateway-attachments", "describe-addresses", "describe-availability-zones",
		"describe-regions", "describe-tags", "describe-launch-templates", "describe-key-pairs", "describe-prefix-lists",
		"describe-managed-prefix-lists", "describe-flow-logs", "describe-capacity-reservations",
	}, nil, "network and instance metadata"},
	{"A4", "elbv2", []string{
		"describe-load-balancers", "describe-load-balancer-attributes", "describe-target-groups", "describe-target-group-attributes",
		"describe-target-health", "describe-tags",
	}, nil, "configuration"},
	{"A4", "autoscaling", []string{
		"describe-auto-scaling-groups", "describe-auto-scaling-instances", "describe-scaling-activities", "describe-lifecycle-hooks",
		"describe-policies", "describe-warm-pool", "describe-tags",
	}, nil, "configuration"},
	{"A4", "ecr", []string{"describe-repositories", "describe-images", "describe-image-scan-findings", "list-images"}, nil, "image metadata"},
	{"A4", "acm", []string{"list-certificates", "describe-certificate"}, nil, "certificate metadata"},
	{"A4", "rds", []string{
		"describe-db-instances", "describe-db-clusters", "describe-db-snapshots", "describe-db-cluster-snapshots", "describe-events",
		"describe-db-parameter-groups", "describe-db-cluster-parameter-groups", "describe-db-subnet-groups",
		"describe-pending-maintenance-actions", "describe-db-engine-versions", "describe-certificates",
	}, nil, "configuration"},
	{"A4", "cloudwatch", []string{"list-metrics", "get-metric-data", "get-metric-statistics", "describe-alarms"}, nil, "numbers and alarms"},
	{"A5", "iam", []string{"get-*", "list-*"}, []string{"get-credential-report"}, "policy and configuration"},
	{"A5", "kms", []string{"describe-key", "list-*", "get-key-policy", "get-key-rotation-status"}, nil, "key configuration, no key material"},
	{"A5", "s3api", []string{"list-buckets", "get-bucket-*"}, nil, "bucket configuration, no objects"},
	{"A5", "logs", []string{"describe-log-groups"}, nil, "log group names, no log lines"},
}

// awsAsk are rows ruled ask (ENG-39219): each run is a card.
var awsAsk = []awsRow{
	{"A6", "payment-cryptography", []string{"list-keys", "get-key", "list-aliases", "get-alias"}, nil,
		"the HSM key inventory is in scope even without key material"},
	{"A7", "guardduty", []string{"list-findings", "get-findings"}, nil, "security event data"},
	{"A7", "cloudtrail", []string{"lookup-events"}, nil, "events carry request parameters, which can hold sensitive values"},
}

func (r awsRow) matches(service, op string) bool {
	if r.service != service {
		return false
	}
	for _, e := range r.except {
		if opMatches(e, op) {
			return false
		}
	}
	for _, p := range r.ops {
		if opMatches(p, op) {
			return true
		}
	}
	return false
}

func findAWS(rows []awsRow, service, op string) (awsRow, bool) {
	for _, r := range rows {
		if r.matches(service, op) {
			return r, true
		}
	}
	return awsRow{}, false
}

func classifyAWS(args []string) Verdict {
	if len(args) < 2 {
		return ask("an aws step names its service and operation first")
	}
	service, op := strings.ToLower(args[0]), strings.ToLower(args[1])
	if r, ok := findAWS(awsNever, service, op); ok {
		return Verdict{Never, r.id, fmt.Sprintf("aws %s %s is never run on PCI: %s", service, op, r.reason)}
	}
	if r, ok := findAWS(awsAsk, service, op); ok {
		return Verdict{Ask, r.id, fmt.Sprintf("aws %s %s asks each time: %s", service, op, r.reason)}
	}
	r, ok := findAWS(awsAllow, service, op)
	if !ok {
		return ask(fmt.Sprintf("aws %s %s is not on the allow table", service, op))
	}
	if why := unsafeAWSArg(args[2:]); why != "" {
		return Verdict{Ask, r.id, why}
	}
	return Verdict{Allow, r.id, fmt.Sprintf("aws %s %s: %s", service, op, r.reason)}
}

// awsUnsafeOptions change what the CLI reads, prints or where it connects.
// The CLI accepts any unambiguous prefix of an option, so each matches its
// prefixes too.
var awsUnsafeOptions = []string{
	"debug", "cli-input-json", "cli-input-yaml", "generate-cli-skeleton", "endpoint-url", "ca-bundle", "no-verify-ssl",
	"profile", "region", "cli-binary-format",
}

// unsafeAWSArg is why an allow-row step's arguments keep it from running
// without a card, or empty.
func unsafeAWSArg(args []string) string {
	for _, arg := range args {
		lower := strings.ToLower(arg)
		for _, scheme := range []string{"file://", "fileb://", "http://", "https://"} {
			if strings.Contains(lower, scheme) {
				return fmt.Sprintf("%q reads from %s, which hopper cannot see", arg, scheme)
			}
		}
		name, isOption := strings.CutPrefix(lower, "--")
		if !isOption {
			continue
		}
		name, _, _ = strings.Cut(name, "=")
		for _, unsafe := range awsUnsafeOptions {
			if name != "" && strings.HasPrefix(unsafe, name) {
				return fmt.Sprintf("--%s changes what the CLI reads, prints or connects to", unsafe)
			}
		}
	}
	return ""
}
