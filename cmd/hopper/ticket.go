package main

import (
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/linear"
)

var ticketCmd = &cobra.Command{
	Use:   "ticket [<ticket>]",
	Short: "Print a Linear ticket: title, state, description and comments",
	Long: `Print a Linear ticket: its title, state, description and people's comments,
oldest first. With no ticket, it is this session's task's ticket. The daemon
reads Linear for you; a session has no Linear tool of its own.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		params := map[string]string{}
		if len(args) == 1 {
			params["ticket"] = args[0]
		} else {
			id, err := agentSession("ticket")
			if err != nil {
				return fmt.Errorf("%w; name a ticket: hopper ticket ENG-123", err)
			}
			params["session_id"] = id
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var t linear.Ticket
		if err := c.Call(cmd.Context(), "ticket.show", params, &t); err != nil {
			return err
		}
		printTicket(t)
		return nil
	},
}

func printTicket(t linear.Ticket) {
	out := os.Stdout
	fmt.Fprintf(out, "%s: %s\n", t.Identifier, t.Title)
	fmt.Fprintf(out, "State: %s\n", t.State)
	if t.URL != "" {
		fmt.Fprintf(out, "URL: %s\n", t.URL)
	}
	fmt.Fprintln(out)
	if desc := strings.TrimSpace(t.Description); desc != "" {
		fmt.Fprintln(out, desc)
	} else {
		fmt.Fprintln(out, "(no description)")
	}
	if len(t.Comments) == 0 {
		fmt.Fprintln(out, "\nNo comments.")
		return
	}
	fmt.Fprintf(out, "\nComments (%d):\n", len(t.Comments))
	for _, c := range t.Comments {
		fmt.Fprintf(out, "\n--- %s, %s\n%s\n", c.Author, c.CreatedAt.Local().Format("2006-01-02 15:04"), strings.TrimSpace(c.Body))
	}
}

func init() {
	rootCmd.AddCommand(ticketCmd)
}
