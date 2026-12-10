package approve

import (
	"errors"
	"slices"
	"testing"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/tailnet"
)

const threeReads = `for ns in api billing ledger; do
  kubectl --context eks-staging -n "$ns" get deploy -o name
done
`

func scriptRun() run.Request {
	return run.Request{
		Site:    run.SiteLaptop,
		Summary: "List deployments in three namespaces",
		Files: []run.Attachment{
			{Name: "list.sh", Data: []byte(threeReads)},
			{Name: "ids.txt", Data: []byte("a\nb\n")},
		},
		Steps: []run.Step{{Tool: run.ToolScript, File: "list.sh"}},
	}
}

func muteRun() run.Request {
	return run.Request{
		Site:    run.SiteProxy,
		Summary: "Mute the flapping monitor",
		Steps: []run.Step{{
			Tool: run.ToolHTTP, Method: "POST", Resource: "datadog", Path: "/api/v1/monitor/123/mute", Body: `{"end": 1765400000}`,
		}},
	}
}

func TestAScriptStepIsShownInFullNeverGrantableAndRunsWithItsFiles(t *testing.T) {
	h := newHarness(t, scripted{stdout: "deployment.apps/api\n"})
	v := h.offer(scriptRun())

	shown := h.status(v.ID)
	if shown.Problem != "" || shown.Digest == "" {
		t.Fatalf("problem %q, digest %q", shown.Problem, shown.Digest)
	}
	ss := shown.Steps[0]
	if ss.Script == nil || ss.Script.File != "list.sh" || ss.Script.Text != threeReads {
		t.Fatalf("script = %+v; want list.sh in full", ss.Script)
	}
	if want := []run.FileInfo{{Name: "ids.txt", Size: 4}, {Name: "list.sh", Size: len(threeReads)}}; !slices.Equal(ss.Script.Files, want) {
		t.Errorf("files = %v; want %v", ss.Script.Files, want)
	}
	if !ss.NeverGrantable || ss.Resolved != nil || ss.HTTP != nil {
		t.Errorf("step = %+v; want it never grantable, with no target", ss)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, shown.Digest, nil); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if st := h.settle(v.ID); st.Steps[0].State != StepSucceeded {
		t.Fatalf("state = %s: %s", st.Steps[0].State, st.Steps[0].Summary)
	}
	h.site.mu.Lock()
	ran := h.site.commands
	h.site.mu.Unlock()
	if len(ran) != 1 || !slices.Equal(ran[0].Argv, []string{"bash", "list.sh"}) || string(ran[0].Files["ids.txt"]) != "a\nb\n" {
		t.Errorf("ran %+v; want bash list.sh beside both files", ran)
	}
}

func TestAnHTTPStepShowsTheMethodTheFullURLAndTheBody(t *testing.T) {
	h := newHarness(t)
	h.proxy.script = []scripted{{stdout: `{"ok": true}`, stderr: "HTTP 200 OK\n"}}
	v := h.offer(muteRun())

	shown := h.status(v.ID)
	if shown.Problem != "" {
		t.Fatalf("problem %q", shown.Problem)
	}
	ss := shown.Steps[0]
	want := run.HTTPView{Method: "POST", URL: "https://internalappsproxy-service-live.tail3d4e4.ts.net/resources/datadog/api/v1/monitor/123/mute", Body: `{"end": 1765400000}`}
	if ss.HTTP == nil || *ss.HTTP != want {
		t.Errorf("http = %+v; want %+v", ss.HTTP, want)
	}
	if ss.NeverGrantable || ss.Action != "POST datadog" || shown.Tailnet != tailnet.Main {
		t.Errorf("step = %+v, tailnet %q", ss, shown.Tailnet)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, shown.Digest, nil); err != nil {
		t.Fatalf("approve: %v", err)
	}
	if st := h.settle(v.ID); st.Steps[0].State != StepSucceeded || st.Steps[0].Summary != "{\"ok\": true}HTTP 200 OK" {
		t.Errorf("step = %s %q", st.Steps[0].State, st.Steps[0].Summary)
	}
}

func TestTheDigestCoversTheScriptItsFilesAndTheBody(t *testing.T) {
	digest := func(r run.Request) string {
		t.Helper()
		cmds, err := r.Compose()
		if err != nil {
			t.Fatal(err)
		}
		return Digest(r, cmds, make([]run.Resolved, len(cmds)))
	}
	script := scriptRun()
	base := digest(script)
	script.Files[0].Data = []byte(threeReads + "kubectl delete ns api\n")
	if digest(script) == base {
		t.Error("changing the script left the digest as it was")
	}
	script = scriptRun()
	script.Files[1].Data = []byte("c\n")
	if digest(script) == base {
		t.Error("changing an attached file left the digest as it was")
	}
	mute := muteRun()
	before := digest(mute)
	mute.Steps[0].Body = `{"end": 1765500000}`
	if digest(mute) == before {
		t.Error("changing the body left the digest as it was")
	}
}

func TestAScriptChangedAfterItWasShownIsRefused(t *testing.T) {
	h := newHarness(t)
	v := h.offer(scriptRun())
	shown := h.status(v.ID)
	h.daemon.mu.Lock()
	h.daemon.runs[0].Run.Files[0].Data = []byte("kubectl delete ns api\n")
	h.daemon.mu.Unlock()
	if err := h.svc.Refresh(h.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Approve(h.ctx, v.ID, shown.Digest, nil); !errors.Is(err, ErrDigestMismatch) {
		t.Errorf("approve = %v; want the digest refused", err)
	}
	if ran := h.site.ran(); len(ran) != 0 {
		t.Errorf("ran %v", ran)
	}
}
