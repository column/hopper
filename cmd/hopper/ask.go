package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var askCmd = &cobra.Command{
	Use:   `ask "<question>" -o "<option>"...`,
	Short: "Ask Ben a question with 2 to 6 options, then end your turn",
	Long: `Ask Ben a question. The question is at most 400 characters, with 2 to 6
options of at most 120 each and optional context of at most 300. End your turn
after asking: the answer arrives as your next message.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		options, _ := cmd.Flags().GetStringArray("option")
		context, _ := cmd.Flags().GetString("context")
		sessionID, err := agentSession("ask")
		if err != nil {
			return err
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		params := map[string]any{"session_id": sessionID, "text": args[0], "options": options, "context": context}
		var req store.Request
		if err := c.Call(cmd.Context(), "request.ask", params, &req); err != nil {
			return err
		}
		fmt.Printf("Asked %s. End your turn now; the answer arrives as your next message.\n", req.ID)
		return nil
	},
}

func init() {
	askCmd.Flags().StringArrayP("option", "o", nil, "An option Ben can pick (repeat for each, 2 to 6)")
	askCmd.Flags().String("context", "", "What Ben needs to know to answer (at most 300 characters)")
	rootCmd.AddCommand(askCmd)
}
