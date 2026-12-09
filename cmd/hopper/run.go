package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/store"
)

var runCmd = &cobra.Command{
	Use:   "run -f <run.yaml>",
	Short: "Ask Ben to run aws or kubectl commands for you, then end your turn",
	Long: `Ask Ben to run commands. The run is a YAML file of steps, each a tool, a
target and an argument list; see the hopper skill for the format. hopper turns
each step into an exact argument list with no shell, and refuses any argument
that sets the target itself, such as --profile, --region, --context or -n.

Limits: reason 300 characters, evidence 600, expected 160; 1 to 10 steps; 100
arguments a step, 4096 bytes each.

--dry-run prints the argument lists and raises nothing. On the laptop,
--resolve also shows the account, role and cluster each step lands on.

End your turn after raising a run: Ben approves it on his laptop, and the
result arrives as your next message.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		file, _ := cmd.Flags().GetString("file")
		dryRun, _ := cmd.Flags().GetBool("dry-run")
		resolve, _ := cmd.Flags().GetBool("resolve")
		if resolve && !dryRun {
			return errors.New("--resolve works with --dry-run; the laptop resolves every run it is asked to approve")
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return fmt.Errorf("read run file: %w", err)
		}
		r, err := run.Parse(data)
		if err != nil {
			return err
		}
		commands, err := r.Compose()
		if err != nil {
			return err
		}
		if dryRun {
			return printDryRun(r, commands, resolve)
		}
		return raiseRun(cmd, r)
	},
}

func raiseRun(cmd *cobra.Command, r *run.Request) error {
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
	fmt.Printf("Raised run %s with %d step(s). End your turn now; Ben approves runs on his laptop, and the result arrives as your next message.\n", req.ID, len(r.Steps))
	return nil
}

func printDryRun(
	r *run.Request,
	commands []run.Command,
	resolve bool,
) error {
	var resolver run.Resolver
	if resolve {
		if r.Site != run.SiteLaptop && r.Site != run.SitePCI {
			return fmt.Errorf("site %s resolves against that site's own config, which hopper cannot read yet; only laptop and pci runs resolve here", r.Site)
		}
		var err error
		if resolver, err = run.LoadLocalResolver(); err != nil {
			return err
		}
	}
	fmt.Printf("Run on %s: %s\n", r.Site, r.Reason)
	fmt.Printf("Evidence: %s\n", r.Evidence)
	if r.Expected != "" {
		fmt.Printf("Expected: %s\n", r.Expected)
	}
	for i, step := range r.Steps {
		c := commands[i]
		fmt.Printf("\nStep %d: %s %s, %s\n", i+1, step.Tool, c.Action, describeTarget(step.Target, c))
		fmt.Printf("  %s\n", run.FormatArgv(c.Argv))
		for _, name := range slices.Sorted(maps.Keys(step.Capture)) {
			fmt.Printf("  captures {{%s}} from %q\n", name, step.Capture[name])
		}
		if !resolve {
			continue
		}
		resolved, err := resolver.Resolve(step, c)
		if err != nil {
			return fmt.Errorf("step %d: %w", i+1, err)
		}
		fmt.Printf("  %s\n", describeResolved(step.Tool, resolved))
	}
	fmt.Println("\nDry run: nothing was raised.")
	return nil
}

func describeTarget(t run.Target, c run.Command) string {
	if c.Tool == run.ToolAWS {
		return fmt.Sprintf("profile %s, region %s", t.Profile, t.Region)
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
	if tool == run.ToolAWS {
		return fmt.Sprintf("resolves to account %s (%s), role %s, region %s", r.AccountID, r.AccountName, r.Role, r.Region)
	}
	return fmt.Sprintf("resolves to cluster %s at %s, namespace %s", r.Cluster, r.Server, r.Namespace)
}

func init() {
	runCmd.Flags().StringP("file", "f", "", "The run file (YAML)")
	runCmd.Flags().Bool("dry-run", false, "Print each step's exact argument list and raise nothing")
	runCmd.Flags().Bool("resolve", false, "With --dry-run, on the laptop: show the account, role and cluster each step lands on")
	_ = runCmd.MarkFlagRequired("file")
	rootCmd.AddCommand(runCmd)
}
