package main

import (
	"fmt"
	"log/slog"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/client"
)

var version = "dev"

// commit is the git commit the binary was built from, empty in a dev build.
var commit = ""

var rootCmd = &cobra.Command{
	Use:           "hopper",
	Short:         "Remote-first agent orchestrator",
	Version:       version,
	SilenceUsage:  true,
	SilenceErrors: true,
	PersistentPreRun: func(cmd *cobra.Command, _ []string) {
		level := slog.LevelInfo
		if verbose, _ := cmd.Flags().GetBool("verbose"); verbose {
			level = slog.LevelDebug
		}
		slog.SetDefault(slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level})))
	},
}

func main() {
	if err := rootCmd.Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "Error:", err)
		os.Exit(1)
	}
}

func homeDir() (string, error) {
	if dir := os.Getenv("HOPPER_HOME"); dir != "" {
		return filepath.Abs(dir)
	}
	userHome, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("find home directory: %w", err)
	}
	return filepath.Join(userHome, ".hopper"), nil
}

func socketPath() (string, error) {
	home, err := homeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "hopper.sock"), nil
}

func daemonClient() (*client.Client, error) {
	sock, err := socketPath()
	if err != nil {
		return nil, err
	}
	return client.New(sock), nil
}

// agentSession is the session an agent command speaks for. hopper sets
// HOPPER_SESSION in every session it starts.
func agentSession(command string) (string, error) {
	id := os.Getenv("HOPPER_SESSION")
	if id == "" {
		return "", fmt.Errorf("hopper %s runs inside a hopper session, and HOPPER_SESSION is not set", command)
	}
	return id, nil
}

func init() {
	rootCmd.PersistentFlags().BoolP("verbose", "v", false, "Log at debug level")
}
