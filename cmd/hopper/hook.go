package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
)

const (
	hookTimeout     = 5 * time.Second
	maxPayloadBytes = 8 << 20
)

var hookCmd = &cobra.Command{
	Use:   "hook <event>",
	Short: "Report a harness hook to the daemon (run by the harness)",
	Long: `Report a harness hook to the daemon. The harness runs this with its hook
payload on stdin. Outside a hopper session (HOPPER_SESSION unset) it does nothing.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		sessionID := os.Getenv("HOPPER_SESSION")
		if sessionID == "" {
			return nil
		}
		payload, err := io.ReadAll(io.LimitReader(os.Stdin, maxPayloadBytes))
		if err != nil {
			return fmt.Errorf("read hook payload: %w", err)
		}
		if len(payload) == 0 {
			payload = []byte("{}")
		}
		if !json.Valid(payload) {
			return fmt.Errorf("hook %s: payload on stdin is not JSON", args[0])
		}
		if args[0] == "SessionStart" {
			if err := writeShellOptions(os.Getenv("CLAUDE_ENV_FILE")); err != nil {
				return err
			}
		}
		c, err := daemonClient()
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), hookTimeout)
		defer cancel()
		params := map[string]any{"session_id": sessionID, "event": args[0], "payload": json.RawMessage(payload)}
		var result api.HookResult
		if err := c.Call(ctx, "session.event", params, &result); err != nil {
			return err
		}
		if result.Output == "" {
			return nil
		}
		_, err = fmt.Fprintln(os.Stdout, result.Output)
		return err
	},
}

// shellOptions is sourced before each of a Claude Code session's shell
// commands. In zsh an unmatched glob, such as grep's --include=*.go, fails the
// whole command; with no_nomatch it passes through as written, as in sh.
const shellOptions = `[ -n "${ZSH_VERSION:-}" ] && setopt no_nomatch`

// writeShellOptions adds shellOptions to the file Claude Code gives a
// SessionStart hook for its session's environment, once.
func writeShellOptions(path string) error {
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("read the session's env file: %w", err)
	}
	if strings.Contains(string(data), shellOptions) {
		return nil
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("open the session's env file: %w", err)
	}
	if _, err := fmt.Fprintln(f, shellOptions); err != nil {
		f.Close()
		return fmt.Errorf("write the session's env file: %w", err)
	}
	return f.Close()
}

func init() {
	rootCmd.AddCommand(hookCmd)
}
