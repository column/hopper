package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/spf13/cobra"
)

const askpassLimit = 3 * time.Minute

var touchNotice = []string{
	"on run argv",
	`display notification (item 1 of argv) with title "hopper: touch your YubiKey"`,
	"end run",
}

var upAskpassCmd = &cobra.Command{
	Use:   "askpass --socket <path> <prompt>",
	Short: "Pass ssh's YubiKey PIN prompt to the hopper page; ssh runs this when hopper up starts the bastion",
	Long: `ssh runs this as SSH_ASKPASS when hopper up opens the bastion connection.
It sends ssh's prompt to hopper up over --socket, and prints the PIN Ben
enters in the page. A dialog from a background process cannot get the
keyboard, and the page already has it.`,
	Hidden: true,
	Args:   cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		prompt := "Enter the PIN for your YubiKey"
		if len(args) == 1 {
			prompt = args[0]
		}
		ctx, cancel := context.WithTimeout(cmd.Context(), askpassLimit)
		defer cancel()
		// ssh sets SSH_ASKPASS_PROMPT to none for a notice it takes down
		// itself, such as the one to touch the key, and to confirm for a
		// yes or no question, which hopper never answers yes.
		switch os.Getenv("SSH_ASKPASS_PROMPT") {
		case "none":
			if err := notify(ctx, prompt); err != nil {
				fmt.Fprintln(os.Stderr, "hopper askpass:", err)
			}
			return nil
		case "confirm":
			return errors.New("hopper askpass answers no to ssh's questions")
		}
		socket, _ := cmd.Flags().GetString("socket")
		pin, err := askPage(ctx, socket, prompt)
		if err != nil {
			return err
		}
		fmt.Println(pin)
		return nil
	},
}

func askPage(ctx context.Context, socket, prompt string) (string, error) {
	if socket == "" {
		return "", errors.New("--socket is required")
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return "", fmt.Errorf("reach hopper up for the PIN: %w", err)
	}
	defer conn.Close()
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return "", fmt.Errorf("set the askpass deadline: %w", err)
		}
	}
	if _, err := fmt.Fprintln(conn, strings.ReplaceAll(prompt, "\n", " ")); err != nil {
		return "", fmt.Errorf("send the prompt to hopper up: %w", err)
	}
	line, err := bufio.NewReader(conn).ReadString('\n')
	pin := strings.TrimSuffix(line, "\n")
	if err != nil || pin == "" {
		return "", errors.New("no PIN was entered in the hopper page")
	}
	return pin, nil
}

func notify(ctx context.Context, text string) error {
	argv := []string{}
	for _, line := range touchNotice {
		argv = append(argv, "-e", line)
	}
	argv = append(argv, text)
	cmd := exec.CommandContext(ctx, "osascript", argv...)
	cmd.Dir = os.TempDir()
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("osascript: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func init() {
	upAskpassCmd.Flags().String("socket", "", "hopper up's socket for PIN prompts")
	upCmd.AddCommand(upAskpassCmd)
}
