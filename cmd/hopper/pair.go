package main

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
)

var pairCmd = &cobra.Command{
	Use:   "pair",
	Short: "Make a new token for the laptop client",
	Long: `Make a new pairing token for the daemon's HTTP API and print it. The daemon
keeps only a hash, so this is the only time the token is shown. Any earlier
token stops working.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		c, err := daemonClient()
		if err != nil {
			return err
		}
		var p store.Pairing
		if err := c.Call(cmd.Context(), "pairing.create", nil, &p); err != nil {
			return err
		}
		fmt.Println(p.Token)
		fmt.Println()
		fmt.Println("This token is shown once; any earlier token no longer works.")
		fmt.Println("Send it as \"Authorization: Bearer <token>\" to the address the daemon was started with (--listen).")
		return nil
	},
}

func init() {
	rootCmd.AddCommand(pairCmd)
}
