package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/workflow"
)

var retroCmd = &cobra.Command{
	Use:   "retro",
	Short: "Record what your task's retro found, for Ben to file",
	Long: `Record what your retro found, once hopper asks for it after your work
lands or merges. Nothing is filed by you: each kind comes to Ben on one card,
and approving it files them in Backlog. Run one command per item; items of a
kind join the same card. A retro that finds nothing runs neither.

A ticket of a plan raises no card: its follow-ups become suggestions to the
plan's agent, as ` + "`hopper plan suggest`" + ` makes them, and hopper files its
findings about hopper once the retro ends.`,
}

var retroFollowUpCmd = &cobra.Command{
	Use:   `follow-up "<title>" [--detail "<what and why>"]`,
	Short: "A follow-up ticket, filed under your task's parent once Ben approves",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return addRetroItem(cmd, workflow.RetroFollowUp, args[0])
	},
}

var retroHopperCmd = &cobra.Command{
	Use:   `hopper "<title>" [--detail "<what and why>"]`,
	Short: "Something about hopper or its skills that slowed you down, filed in the hopper project once Ben approves",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		return addRetroItem(cmd, workflow.RetroHopper, args[0])
	},
}

func addRetroItem(cmd *cobra.Command, kind workflow.RetroKind, title string) error {
	detail, _ := cmd.Flags().GetString("detail")
	sessionID, err := agentSession("retro")
	if err != nil {
		return err
	}
	c, err := daemonClient()
	if err != nil {
		return err
	}
	var added workflow.RetroAdded
	params := map[string]any{"session_id": sessionID, "kind": kind, "title": title, "detail": detail}
	if err := c.Call(cmd.Context(), "retro.add", params, &added); err != nil {
		return err
	}
	fmt.Fprintf(cmd.OutOrStdout(), "Added %q: %s (%s).\n", title, added.To, added.ID)
	return nil
}

func init() {
	for _, c := range []*cobra.Command{retroFollowUpCmd, retroHopperCmd} {
		c.Flags().String("detail", "", "What to do and why, for whoever picks up the ticket")
		retroCmd.AddCommand(c)
	}
	rootCmd.AddCommand(retroCmd)
}
