package main

import (
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var laterCmd = &cobra.Command{
	Use:   "later <title>",
	Short: "File work that cannot happen now as its own ticket, which hopper moves to Todo --at its time",
	Long: "A task does what it can now and closes; it never stays open to wait. Work that has to happen later, " +
		"such as checking a metric a week after a deploy, is a ticket of its own: hopper files it in Backlog under your task's parent " +
		"(or --parent), due on the day it wakes, and moves it to Todo --at that time, where it becomes a task like any other. " +
		"Its agent starts from the ticket alone, so --context (or --context-file) must say what to do and check, how, and what was done before.",
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		at, _ := cmd.Flags().GetString("at")
		when, err := parseWhen(at, time.Now())
		if err != nil {
			return fmt.Errorf("hopper later --at: %w", err)
		}
		text, err := contextFlag(cmd)
		if err != nil {
			return err
		}
		parent, _ := cmd.Flags().GetString("parent")
		sessionID, err := agentSession("later")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var l store.Later
		params := map[string]any{"session_id": sessionID, "title": args[0], "context": text, "at": when, "parent": parent}
		if err := c.Call(cmd.Context(), "later.file", params, &l); err != nil {
			return err
		}
		fmt.Printf("Filed %s in Backlog: %s\nhopper moves it to Todo at %s (%s). Your own task doesn't wait for it.\n",
			l.Ticket, l.Title, l.WakeAt.Local().Format("Mon 2006-01-02 15:04 MST"), l.ID)
		return nil
	},
}

var laterLsCmd = &cobra.Command{
	Use:   "ls",
	Short: "List the later tickets waiting for their time",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var laters []store.Later
		if err := c.Call(cmd.Context(), "later.list", nil, &laters); err != nil {
			return err
		}
		if len(laters) == 0 {
			fmt.Println("No later tickets are waiting.")
			return nil
		}
		for _, l := range laters {
			fmt.Printf("%s  %-9s  %s  %s\n", l.WakeAt.Local().Format("2006-01-02 15:04"), l.Ticket, l.Title, l.ID)
		}
		return nil
	},
}

func contextFlag(cmd *cobra.Command) (string, error) {
	text, _ := cmd.Flags().GetString("context")
	file, _ := cmd.Flags().GetString("context-file")
	switch {
	case text != "" && file != "":
		return "", fmt.Errorf("hopper later: give --context or --context-file, not both")
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return "", fmt.Errorf("read context file: %w", err)
		}
		return string(b), nil
	case text == "":
		return "", fmt.Errorf("hopper later: --context or --context-file is required: what the ticket's agent does, and what it needs to know")
	}
	return text, nil
}

var relativeWhen = regexp.MustCompile(`^(\d+)([mhdw])$`)

// parseWhen reads a wake time: a duration from now (90m, 4h, 3d, 2w), a
// clock time today (18:10), a day (2026-12-18, at 09:00 local time), a local
// time (2026-12-18 14:30) or RFC 3339.
func parseWhen(s string, now time.Time) (time.Time, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return time.Time{}, fmt.Errorf("a time is required: 90m, 3d, 18:10, 2026-12-18, \"2026-12-18 14:30\" or RFC 3339")
	}
	if m := relativeWhen.FindStringSubmatch(s); m != nil {
		n, err := strconv.Atoi(m[1])
		if err != nil {
			return time.Time{}, fmt.Errorf("read %q: %w", s, err)
		}
		unit := map[string]time.Duration{"m": time.Minute, "h": time.Hour, "d": 24 * time.Hour, "w": 7 * 24 * time.Hour}[m[2]]
		return now.Add(time.Duration(n) * unit), nil
	}
	if t, err := time.ParseInLocation("15:04", s, time.Local); err == nil {
		y, m, d := now.In(time.Local).Date()
		return time.Date(y, m, d, t.Hour(), t.Minute(), 0, 0, time.Local), nil
	}
	if t, err := time.ParseInLocation(time.DateOnly, s, time.Local); err == nil {
		return t.Add(9 * time.Hour), nil
	}
	if t, err := time.ParseInLocation("2006-01-02 15:04", s, time.Local); err == nil {
		return t, nil
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t, nil
	}
	return time.Time{}, fmt.Errorf("%q is not a time: give 90m, 3d, 18:10, 2026-12-18, \"2026-12-18 14:30\" or RFC 3339", s)
}

func init() {
	laterCmd.Flags().String("at", "", "When to move it to Todo: 3d, 2w, 2026-12-18 (09:00), \"2026-12-18 14:30\" or RFC 3339 (required)")
	laterCmd.Flags().String("context", "", "What the ticket's agent does and checks, how, and what was done before: the ticket's description")
	laterCmd.Flags().String("context-file", "", "Read the context from a markdown file")
	laterCmd.Flags().String("parent", "", "A tracked parent to file it under; default your task's own")
	laterCmd.AddCommand(laterLsCmd)
	rootCmd.AddCommand(laterCmd)
}
