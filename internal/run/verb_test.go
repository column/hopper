package run

import (
	"slices"
	"testing"
)

func TestActionIsReadFromTheArguments(t *testing.T) {
	tests := []struct {
		tool Tool
		args Args
		want Action
	}{
		{ToolAWS, Args{"eks", "update-nodegroup-version", "--cluster-name", "staging"}, Action{Service: "eks", Operation: "update-nodegroup-version"}},
		{ToolAWS, Args{"ec2", "terminate-instances", "--instance-ids", "i-04ef2bcc21c3a6827"}, Action{Service: "ec2", Operation: "terminate-instances"}},
		{ToolAWS, Args{"s3", "cp", "a", "s3://b"}, Action{Service: "s3", Operation: "cp"}},
		{ToolKubectl, Args{"create", "pdb", "tmp-roll", "--selector", "app=api"}, Action{Verb: "create", Kinds: []string{"pdb"}}},
		{ToolKubectl, Args{"delete", "nodeclaim", "a", "b"}, Action{Verb: "delete", Kinds: []string{"nodeclaim"}}},
		{ToolKubectl, Args{"delete", "Pod/webhook-1", "pod/activator-2"}, Action{Verb: "delete", Kinds: []string{"pod"}}},
		{ToolKubectl, Args{"get", "pods,svc,pods", "-o", "wide"}, Action{Verb: "get", Kinds: []string{"pods", "svc"}}},
		{ToolKubectl, Args{"get", "-l", "app=api", "pods"}, Action{Verb: "get"}},
		{ToolKubectl, Args{"rollout", "restart", "deploy/strimzi-cluster-operator"}, Action{Verb: "rollout restart", Kinds: []string{"deploy"}}},
		{ToolKubectl, Args{"rollout", "--help"}, Action{Verb: "rollout"}},
		{ToolKubectl, Args{"set", "image", "deployment/api", "api=x:1"}, Action{Verb: "set image", Kinds: []string{"deployment"}}},
		{ToolKubectl, Args{"patch", "nodepool", "arm-pool", "--type", "merge"}, Action{Verb: "patch", Kinds: []string{"nodepool"}}},
		{ToolKubectl, Args{"cordon", "ip-10-0-0-1"}, Action{Verb: "cordon", Kinds: []string{"node"}}},
		{ToolKubectl, Args{"drain", "ip-10-0-0-1", "--ignore-daemonsets"}, Action{Verb: "drain", Kinds: []string{"node"}}},
		{ToolKubectl, Args{"logs", "karpenter-69bb7bd554-kvnmk"}, Action{Verb: "logs", Kinds: []string{"pod"}}},
		{ToolKubectl, Args{"logs", "deploy/karpenter"}, Action{Verb: "logs", Kinds: []string{"deploy"}}},
		{ToolKubectl, Args{"exec", "pod-0", "--", "ls"}, Action{Verb: "exec", Kinds: []string{"pod"}}},
		{ToolKubectl, Args{"run", "debug", "--image", "busybox"}, Action{Verb: "run", Kinds: []string{"pod"}}},
		{ToolKubectl, Args{"apply", "-f", "manifest.yaml"}, Action{Verb: "apply"}},
		{ToolKubectl, Args{"auth", "can-i", "delete", "pods"}, Action{Verb: "auth can-i"}},
		{ToolKubectl, Args{"top", "nodes"}, Action{Verb: "top", Kinds: []string{"nodes"}}},
		{ToolKubectl, Args{"wait", "--for=delete", "pod/x"}, Action{Verb: "wait"}},
	}
	for _, tt := range tests {
		t.Run(string(tt.tool)+" "+tt.args[0]+" "+tt.args[1], func(t *testing.T) {
			var got Action
			if tt.tool == ToolAWS {
				got = awsAction(tt.args)
			} else {
				got = kubectlAction(tt.args)
			}
			if got.Service != tt.want.Service || got.Operation != tt.want.Operation || got.Verb != tt.want.Verb || !slices.Equal(got.Kinds, tt.want.Kinds) {
				t.Errorf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestActionString(t *testing.T) {
	for _, tt := range []struct {
		a    Action
		want string
	}{
		{Action{Service: "eks", Operation: "update-nodegroup-version"}, "eks update-nodegroup-version"},
		{Action{Verb: "rollout restart", Kinds: []string{"deploy"}}, "rollout restart deploy"},
		{Action{Verb: "get", Kinds: []string{"pods", "svc"}}, "get pods,svc"},
		{Action{Verb: "apply"}, "apply"},
	} {
		if got := tt.a.String(); got != tt.want {
			t.Errorf("%+v.String() = %q, want %q", tt.a, got, tt.want)
		}
	}
}

func TestActionLeavesOutWordsThatAreNotNames(t *testing.T) {
	got := kubectlAction(Args{"rollout", "re\x1b[2Jstart", "deploy/x"})
	if got.Verb != "rollout" || len(got.Kinds) != 0 {
		t.Errorf("got %+v; want the verb alone", got)
	}
	got = kubectlAction(Args{"delete", "pod\x1b[8m/x,svc"})
	if got.Verb != "delete" || !slices.Equal(got.Kinds, []string{"svc"}) {
		t.Errorf("got %+v; want only svc", got)
	}
}
