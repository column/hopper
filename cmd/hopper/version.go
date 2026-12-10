package main

import (
	"fmt"

	"github.com/spf13/cobra"
)

var versionCmd = &cobra.Command{
	Use:   "version",
	Short: "Print the hopper version",
	Args:  cobra.NoArgs,
	Run: func(cmd *cobra.Command, _ []string) {
		if c, _ := cmd.Flags().GetBool("commit"); c {
			fmt.Println(commit)
			return
		}
		fmt.Println(version)
	},
}

func init() {
	versionCmd.Flags().Bool("commit", false, "print the git commit the binary was built from")
	rootCmd.AddCommand(versionCmd)
}
