package main

import (
	"errors"

	"github.com/spf13/cobra"
)

var upCmd = &cobra.Command{
	Use:   "up",
	Short: "Run the laptop client (not built yet)",
	Args:  cobra.NoArgs,
	RunE: func(*cobra.Command, []string) error {
		return errors.New("hopper up is not built yet")
	},
}

func init() {
	rootCmd.AddCommand(upCmd)
}
