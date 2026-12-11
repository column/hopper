package e2e

import (
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"testing"
	"time"
)

// laptopFakeTools are the commands `hopper up` runs, standing in for the real
// ones: each logs its arguments. The fake tailscale keeps the laptop's
// tailnet in $FAKE_TAILNET, starting on column.com, and kubectl logs the
// tailnet it ran on. The fake aws prints $FAKE_AWS_OUT when it exists. Any
// columnctl call fails.
var laptopFakeTools = map[string]string{
	"aws": `echo "aws $*" >> "$FAKE_LOG"
if [ -f "$FAKE_AWS_OUT" ]; then cat "$FAKE_AWS_OUT"; else echo '{"clusters": ["pci-prod-west"]}'; fi`,
	"kubectl": `echo "kubectl $* on $(cat "$FAKE_TAILNET")" >> "$FAKE_LOG"
echo '{"items": []}'`,
	"tailscale": `echo "tailscale $*" >> "$FAKE_LOG"
on=$(cat "$FAKE_TAILNET")
main=false; pci=false
[ "$on" = column.com ] && main=true
[ "$on" = _column_pci ] && pci=true
case "$1 $2" in
"status --json") echo "{\"BackendState\": \"Running\", \"CurrentTailnet\": {\"Name\": \"$on\"}}" ;;
"switch --list") echo "[{\"id\": \"main\", \"tailnet\": \"column.com\", \"selected\": $main}, {\"id\": \"pci\", \"tailnet\": \"_column_pci\", \"selected\": $pci}]" ;;
"switch main") echo column.com > "$FAKE_TAILNET" ;;
"switch pci") echo _column_pci > "$FAKE_TAILNET" ;;
*) exit 1 ;;
esac`,
	"columnctl": `echo "columnctl $*" >> "$FAKE_LOG"
exit 1`,
}

const (
	pciAWSConfig = `[profile pci-prod]
sso_account_id = 767828725818
sso_role_name = PciReadOnly
`
	pciKubeconfig = `clusters:
  - name: eks-pci-prod-west
    cluster: {server: "https://eks-pci-prod-west.tail95b85b.ts.net"}
contexts:
  - name: eks-pci-prod-west
    context: {cluster: eks-pci-prod-west}
`
)

// laptop is a scratch `hopper up` paired with the scratch daemon, with fake
// aws, kubectl, tailscale and columnctl first on its PATH.
type laptop struct {
	home, fakeLog, upLog string
}

func startLaptop(t *testing.T, d *daemon, clientConfig map[string]any) *laptop {
	t.Helper()
	home, err := os.MkdirTemp("", "hopper-up")
	if err != nil {
		t.Fatal(err)
	}
	l := &laptop{home: home, fakeLog: filepath.Join(home, "fake-tools.log"), upLog: filepath.Join(home, "up.log")}
	bin, user := filepath.Join(home, "bin"), filepath.Join(home, "user")
	for _, dir := range []string{bin, user} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	for name, body := range laptopFakeTools {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{"aws-config": pciAWSConfig, "kubeconfig": pciKubeconfig, "fake-tools.log": "", "tailnet": "column.com\n"}
	cfg, err := json.Marshal(clientConfig)
	if err != nil {
		t.Fatal(err)
	}
	files["client.json"] = string(cfg)
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(home, name), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	env := append(scrubbedEnv(),
		"HOPPER_HOME="+home, "HOME="+user, "FAKE_LOG="+l.fakeLog,
		"FAKE_TAILNET="+filepath.Join(home, "tailnet"), "FAKE_AWS_OUT="+filepath.Join(home, "aws-out"),
		"AWS_CONFIG_FILE="+filepath.Join(home, "aws-config"), "KUBECONFIG="+filepath.Join(home, "kubeconfig"),
		"PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"),
	)
	logFile, err := os.Create(l.upLog)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(hopperBin, "up", "--no-window", "--listen", freeAddr(t))
	cmd.Env, cmd.Stdout, cmd.Stderr = env, logFile, logFile
	if err := cmd.Start(); err != nil {
		t.Fatalf("start hopper up: %v", err)
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		logFile.Close()
		close(exited)
	}()
	t.Cleanup(func() {
		if err := cmd.Process.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("stop hopper up: %v", err)
		}
		select {
		case <-exited:
		case <-time.After(10 * time.Second):
			t.Error("hopper up did not stop within 10s of SIGTERM; killing it")
			_ = cmd.Process.Kill()
			<-exited
		}
		if t.Failed() {
			t.Logf("hopper up log:\n%s", d.readFile(l.upLog))
			t.Logf("fake tools log:\n%s", d.readFile(l.fakeLog))
		}
		if err := os.RemoveAll(home); err != nil {
			t.Errorf("remove laptop home: %v", err)
		}
	})
	return l
}

func (d *daemon) raiseRun(session, yaml string) (string, error) {
	d.t.Helper()
	id, _, err := d.raise(session, yaml)
	return id, err
}

// raise raises a run as the session's agent, with flags such as --wait, and
// returns its ID and what hopper run printed.
func (d *daemon) raise(session, yaml string, flags ...string) (string, string, error) {
	d.t.Helper()
	path := filepath.Join(d.home, "run-"+strings.ReplaceAll(time.Now().Format(time.RFC3339Nano), ":", "")+".yaml")
	if err := os.WriteFile(path, []byte(yaml), 0o600); err != nil {
		d.t.Fatal(err)
	}
	out, err := d.runAs([]string{"HOPPER_SESSION=" + session}, append([]string{"run", "-f", path}, flags...)...)
	if err != nil {
		return "", out, err
	}
	id := regexp.MustCompile(`Raised run (\S+) `).FindStringSubmatch(out)
	if id == nil {
		d.t.Fatalf("hopper run printed:\n%s", out)
	}
	return id[1], out, nil
}

func pciRunFile(step string) string {
	return "site: pci\nsummary: e2e allowlist, read only\nsteps:\n" + step
}

const (
	allowAWSStep  = "  - {title: A step, tool: aws, target: {profile: pci-prod, region: us-west-2}, args: [eks, list-clusters]}\n"
	askAWSStep    = "  - {title: A step, tool: aws, target: {profile: pci-prod, region: us-west-2}, args: [guardduty, list-findings, --detector-id, d]}\n"
	neverAWSStep  = "  - {title: A step, tool: aws, target: {profile: pci-prod, region: us-west-2}, args: [secretsmanager, get-secret-value, --secret-id, x]}\n"
	allowKubeStep = "  - {title: A step, tool: kubectl, target: {context: eks-pci-prod-west}, args: [get, nodes]}\n"
	neverKubeStep = "  - {title: A step, tool: kubectl, target: {context: eks-pci-prod-west, namespace: app}, args: [get, secret/x, -o, yaml]}\n"
)

func runState(e event, request, state string) bool {
	return e.Type == "run.updated" && e.field("request") == request && e.field("state") == state
}

func (d *daemon) runStates(request string) []string {
	var states []string
	for _, e := range d.events() {
		if strings.HasPrefix(e.Type, "run.") && e.field("request") == request {
			states = append(states, e.field("state"))
		}
	}
	return states
}

// TestPCIAllowlisted: with pci_allowlist on, an allow-table pci run runs
// with no card, a run with an ask-table step waits for Ben, a never-table
// step cannot be raised, and an allow-table kubectl run waits for the PCI
// tailnet without switching to it.
func TestPCIAllowlisted(t *testing.T) {
	parallel(t)
	d := startDaemon(t)
	created := d.hopper("task", "new", "--title", "e2e: pci allowlist", "--dir", t.TempDir())
	sessionID := regexp.MustCompile(`Session (sess_\S+) `).FindStringSubmatch(created)
	if sessionID == nil {
		t.Fatalf("hopper task new printed:\n%s", created)
	}
	session := sessionID[1]
	l := startLaptop(t, d, map[string]any{"url": "http://" + d.addr, "token": d.token, "pci_allowlist": true})

	for _, step := range []string{neverAWSStep, neverKubeStep} {
		_, err := d.raiseRun(session, pciRunFile(step))
		if err == nil || !strings.Contains(err.Error(), "never table row") {
			t.Errorf("raising a never-table step: err = %v, want a refusal naming its row", err)
		}
	}

	asked, err := d.raiseRun(session, pciRunFile(allowAWSStep+askAWSStep))
	if err != nil {
		t.Fatal(err)
	}
	allowed, err := d.raiseRun(session, pciRunFile(allowAWSStep))
	if err != nil {
		t.Fatal(err)
	}
	d.waitForEvent("the allow-table run succeeds with no card", func(e event) bool { return runState(e, allowed, "succeeded") })
	if states := d.runStates(asked); strings.Contains(strings.Join(states, " "), "approved") {
		t.Errorf("the run with an ask step went %v; want it pending for Ben", states)
	}

	clusterRead, err := d.raiseRun(session, pciRunFile(allowKubeStep))
	if err != nil {
		t.Fatal(err)
	}
	d.waitForEvent("the kubectl run is allowlisted", func(e event) bool { return runState(e, clusterRead, "approved") })
	time.Sleep(2 * time.Second)
	if states := d.runStates(clusterRead); strings.Contains(strings.Join(states, " "), "running") {
		t.Errorf("the kubectl run went %v on column.com; want it held for the PCI tailnet", states)
	}
	log := d.readFile(l.fakeLog)
	if strings.Contains(log, "kubectl") || strings.Contains(log, "tailscale switch pci") || strings.Contains(log, "columnctl") {
		t.Errorf("fake tools log:\n%s\nwant no kubectl, no switch and no columnctl", log)
	}
	if n := strings.Count(log, "aws "); n != 1 || !strings.Contains(log, "aws --profile pci-prod --region us-west-2 eks list-clusters") {
		t.Errorf("fake tools log:\n%s\nwant exactly the allow-table aws call", log)
	}
}
