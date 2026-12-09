package main

import (
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

var runsCmd = &cobra.Command{
	Use:   "runs [--task <id>] [--since <duration or time>]",
	Short: "List the runs every session raised, and how each ended",
	Long: `List runs, newest last, with each step's state, exit code and duration. The
run log is shared: any session sees every task's runs. --since takes a
duration back from now (90m, 24h) or an RFC 3339 time. 'hopper runs show <id>'
prints one run with the end of each step's output. The full output stays on
Ben's laptop.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		taskID, _ := cmd.Flags().GetString("task")
		rawSince, _ := cmd.Flags().GetString("since")
		since, err := parseSince(rawSince, time.Now())
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var runs []workflow.RunView
		if err := c.Call(cmd.Context(), "run.list", map[string]any{"task_id": taskID, "since": since}, &runs); err != nil {
			return err
		}
		if len(runs) == 0 {
			fmt.Printf("No runs since %s\n", since.Local().Format(time.DateTime))
			return nil
		}
		for _, v := range runs {
			printRunHeader(v)
			for _, st := range v.Steps {
				fmt.Printf("  %s\n", runStepLine(st))
			}
		}
		return nil
	},
}

var runsShowCmd = &cobra.Command{
	Use:   "show <run>",
	Short: "Show one run with the end of each step's output",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var v workflow.RunView
		if err := c.Call(cmd.Context(), "run.show", map[string]any{"id": args[0]}, &v); err != nil {
			return err
		}
		printRunHeader(v)
		fmt.Printf("  evidence: %s\n", v.Run.Evidence)
		if v.Run.Expected != "" {
			fmt.Printf("  expected: %s\n", v.Run.Expected)
		}
		if len(v.Answer) > 0 {
			fmt.Printf("  answer: %s\n", v.Answer)
		}
		for _, st := range v.Steps {
			fmt.Printf("\n  %s\n", runStepLine(st))
			if st.OutputRef != "" {
				fmt.Printf("    full output on the laptop: %s\n", st.OutputRef)
			}
			if st.Summary != "" {
				fmt.Printf("    %s\n", strings.ReplaceAll(st.Summary, "\n", "\n    "))
			}
		}
		return nil
	},
}

func printRunHeader(v workflow.RunView) {
	fmt.Printf("%s  %s  task %s  on %s, raised %s ago by %s\n  %s\n",
		v.ID, v.Outcome, v.TaskID, v.Run.Site, age(v.CreatedAt), v.SessionID, v.Run.Reason)
}

func runStepLine(st store.Run) string {
	line := fmt.Sprintf("%d. %-9s", st.Step, st.State)
	if st.ExitCode != nil {
		line += fmt.Sprintf("  exit %d", *st.ExitCode)
	}
	if !st.StartedAt.IsZero() && !st.EndedAt.IsZero() {
		line += "  " + st.EndedAt.Sub(st.StartedAt).Round(time.Millisecond).String()
	}
	return line + "  " + strings.Join(st.Argv, " ")
}

func parseSince(raw string, now time.Time) (time.Time, error) {
	if d, err := time.ParseDuration(raw); err == nil {
		return now.Add(-d), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("--since %q is neither a duration like 24h nor an RFC 3339 time", raw)
	}
	return t, nil
}

func init() {
	runsCmd.Flags().String("task", "", "Only runs of this task")
	runsCmd.Flags().String("since", "24h", "Only runs raised since this long ago, or since this RFC 3339 time")
	runsCmd.AddCommand(runsShowCmd)
	rootCmd.AddCommand(runsCmd)
}
