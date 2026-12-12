package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/tailnet"
)

var runCmd = &cobra.Command{
	Use:   "run -f <run.yaml>",
	Short: "Ask Ben to run aws, kubectl, script, http, gh, depot or terraform steps for you, then end your turn",
	Long: `Ask Ben to run commands. The run is a YAML file of steps; see the hopper
skill for the format. An aws or kubectl step is a tool, a target and an
argument list: hopper turns it into an exact argument list with no shell, and
refuses any argument that sets the target itself, such as --profile, --region,
--context or -n. A script step runs an attached file with bash, shown to Ben
in full and never covered by a grant. An http step (site proxy) is a POST,
PUT, PATCH or DELETE to internalappsproxy that the laptop makes as Ben.

gh and depot run on the laptop only, and only rerun CI: gh takes
[run, rerun, <run-id>] with an optional --failed and target.repo; depot takes
[ci, retry, <run-id>, --failed, --workflow, <workflow-id>] with target.org,
and [ci, workflow, show, <workflow-id>, --output, json] to find the run ID.

terraform runs on the bastion only, with target repo (column/column), ref (a
pushed commit's full SHA) and root: [plan] plans it and keeps the plan file on
the devbox; [apply, <plan run ID>] applies exactly that saved plan.

Limits: reason 300 characters, evidence 600, expected 160; 1 to 10 steps; 100
arguments a step, 4096 bytes each; 5 attached files, 256 KB in total; an http
body of 64 KB.

--dry-run prints the argument lists and raises nothing. On the laptop,
--resolve also shows the account, role and cluster each step lands on.

End your turn after raising a run: Ben approves it on his laptop, and the
result arrives as your next message. With --wait (at most 10m) hopper run
blocks until the result is ready and prints it, for a short run Ben is about to
approve, or for a run inside a live grant, which runs without asking; if the
bound passes first it says the run is pending, and the result arrives as your
next message.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		file, _ := cmd.Flags().GetString("file")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		resolve, _ := cmd.Flags().GetBool("resolve")
		wait, _ := cmd.Flags().GetDuration("wait")
		if wait < 0 || wait > api.MaxRunWait {
			return fmt.Errorf("--wait is at most %s; a longer run's result arrives as your next message", api.MaxRunWait)
		}
		if resolve && !dryRun {
			return errors.New("--resolve works with --dry-run; the laptop resolves every run it is asked to approve")
		}
		r, err := run.ReadFile(file)
		if err != nil {
			return err
		}
		if err := r.Validate(); err != nil {
			return err
		}
		commands, err := r.Compose()
		if err != nil {
			return err
		}
		if dryRun {
			return printDryRun(cmd.Context(), r, commands, resolve)
		}
		return raiseRun(cmd, r, wait)
	},
}

func raiseRun(
	cmd *cobra.Command,
	r *run.Request,
	wait time.Duration,
) error {
	sessionID, err := agentSession("run")
	if err != nil {
		return err
	}
	c, err := daemonClient()
	if err != nil {
		return err
	}
	params := struct {
		SessionID string `json:"session_id"`
		*run.Request
	}{sessionID, r}
	var req store.Request
	if err := c.Call(cmd.Context(), "run.raise", params, &req); err != nil {
		return err
	}
	if wait == 0 {
		fmt.Printf("Raised run %s with %d step(s). End your turn now; Ben approves runs on his laptop, and the result arrives as your next message.\n", req.ID, len(r.Steps))
		return nil
	}
	fmt.Printf("Raised run %s with %d step(s). Waiting up to %s for Ben to approve it and for the result...\n", req.ID, len(r.Steps), wait)
	ctx, cancel := context.WithTimeout(cmd.Context(), wait+time.Minute)
	defer cancel()
	var result api.RunWaitResult
	if err := c.Call(ctx, "run.wait", map[string]any{"request_id": req.ID, "timeout": wait}, &result); err != nil {
		return err
	}
	if !result.Done && result.Message != "" {
		fmt.Printf("%s: %s\n", req.ID, result.Message)
		return nil
	}
	if !result.Done {
		fmt.Printf("Run %s is still pending after %s. End your turn now; the result arrives as your next message.\n", req.ID, wait)
		return nil
	}
	fmt.Println(result.Message)
	if err := c.Call(cmd.Context(), "run.ack", map[string]any{"request_id": req.ID}, nil); err != nil {
		slog.Warn("tell the daemon the result arrived; it will also be pasted into the session", "request", req.ID, "err", err)
	}
	return nil
}

func printDryRun(
	ctx context.Context,
	r *run.Request,
	commands []run.Command,
	resolve bool,
) error {
	var resolver site.Site
	if resolve {
		switch r.Site {
		case run.SiteLaptop:
			resolver = site.NewLaptop(tailnet.New())
		case run.SitePCI:
			resolver = site.NewPCI(tailnet.New())
		case run.SiteProxy:
			resolver = site.NewProxy(proxyURL(), tailnet.New())
		default:
			return fmt.Errorf("site %s resolves against that site's own config, which hopper cannot read yet; only laptop, pci and proxy runs resolve here", r.Site)
		}
	}
	fmt.Printf("Run on %s: %s\n", r.Site, r.Overview())
	for i, step := range r.Steps {
		c := commands[i]
		printStep(i, step, c)
		for _, name := range slices.Sorted(maps.Keys(step.Capture)) {
			fmt.Printf("  captures {{%s}} from %q\n", name, step.Capture[name])
		}
		if !resolve {
			continue
		}
		resolved, err := resolver.Resolve(ctx, step, c)
		if err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		fmt.Printf("  %s\n", describeResolved(step.Tool, resolved))
	}
	fmt.Println("\nDry run: nothing was raised.")
	return nil
}

func printStep(i int, step run.Step, c run.Command) {
	fmt.Printf("\nStep %d: %s\n", i+1, step.Title)
	switch c.Tool {
	case run.ToolScript:
		fmt.Printf("  script %s, never covered by a grant\n", run.FormatArgv(c.Argv))
		v := c.ScriptView()
		for _, f := range v.Files {
			fmt.Printf("  file %s, %d bytes\n", f.Name, f.Size)
		}
		fmt.Printf("  --- %s ---\n%s", v.File, v.Text)
		if !strings.HasSuffix(v.Text, "\n") {
			fmt.Println()
		}
		fmt.Printf("  --- end of %s ---\n", v.File)
	case run.ToolHTTP:
		fmt.Printf("  http %s %s\n", c.HTTP.Method, c.HTTP.ProxyPath())
		if c.HTTP.Body != "" {
			fmt.Printf("  body: %s\n", c.HTTP.Body)
		}
	default:
		fmt.Printf("  %s %s, %s\n", step.Tool, c.Action, describeTarget(step.Target, c))
		fmt.Printf("  %s\n", run.FormatArgv(c.Argv))
	}
}

func describeTarget(t run.Target, c run.Command) string {
	switch c.Tool {
	case run.ToolAWS:
		return fmt.Sprintf("profile %s, region %s", t.Profile, t.Region)
	case run.ToolGH:
		return "repo " + t.Repo
	case run.ToolDepot:
		return "org " + t.Org
	case run.ToolTerraform:
		where := fmt.Sprintf("root %s of %s at %s", t.Root, t.Repo, t.Ref)
		if t.Profile != "" {
			where += ", as profile " + t.Profile
		}
		return where
	}
	switch c.Namespace {
	case "":
		return fmt.Sprintf("context %s, the context's default namespace", t.Context)
	case run.AllNamespaces:
		return fmt.Sprintf("context %s, all namespaces", t.Context)
	default:
		return fmt.Sprintf("context %s, namespace %s", t.Context, c.Namespace)
	}
}

func describeResolved(tool run.Tool, r run.Resolved) string {
	switch tool {
	case run.ToolScript:
		return "runs in a new directory holding the attached files"
	case run.ToolHTTP:
		return "resolves to " + r.URL
	case run.ToolAWS:
		return fmt.Sprintf("resolves to account %s (%s), role %s, region %s", r.AccountID, r.AccountName, r.Role, r.Region)
	case run.ToolGH:
		return "runs as the laptop's gh login, on " + r.Repo
	case run.ToolDepot:
		return "runs as the laptop's depot login, in org " + r.Org
	}
	namespace := r.Namespace
	if namespace == "" {
		namespace = "the context's default"
	}
	if r.Cluster == "" {
		return fmt.Sprintf("resolves to context %s, namespace %s", r.Context, namespace)
	}
	return fmt.Sprintf("resolves to cluster %s at %s, namespace %s", r.Cluster, r.Server, namespace)
}

var runWithdrawCmd = &cobra.Command{
	Use:   "withdraw <run id>",
	Short: "Take back a run Ben has not decided yet",
	Long: `Take back a run your task raised that the work no longer needs. Its card
leaves Ben's page and none of its steps runs, and no result comes back. Once
Ben approves or denies any step, the run is his and cannot be withdrawn.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID, err := agentSession("run withdraw")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		if err := c.Call(cmd.Context(), "run.withdraw", map[string]any{"session_id": sessionID, "request_id": args[0]}, nil); err != nil {
			return err
		}
		fmt.Printf("Withdrew run %s.\n", args[0])
		return nil
	},
}

func init() {
	runCmd.AddCommand(runWithdrawCmd)
	runCmd.Flags().StringP("file", "f", "", "The run file (YAML)")
	runCmd.Flags().Bool("dry-run", false, "Print each step's exact argument list and raise nothing")
	runCmd.Flags().Duration("wait", 0, "Wait this long (at most 10m) for the result and print it, instead of ending your turn")
	runCmd.Flags().Bool("resolve", false, "With --dry-run, on the laptop: show the account, role and cluster each step lands on")
	_ = runCmd.MarkFlagRequired("file")
	rootCmd.AddCommand(runCmd)
}
