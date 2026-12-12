package main

import (
	"errors"
	"fmt"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/workflow"
)

var landedCmd = &cobra.Command{
	Use:   "landed <commit>",
	Short: "Tell hopper your task's work landed on main as <commit>",
	Long: `For a repo that lands on main rather than through a pull request: tell
hopper the land command put your work on main as <commit>, the commit ID it
printed. hopper fetches origin and checks that its default branch has the
commit, then moves the task to stage landed. For a repo with no deploy
command that is the last step, and Ben gets the card that closes the task.
The land skill says when to run it.`,
	Args: cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		t, err := callLand(cmd, "landed", "task.landed", map[string]any{"commit": args[0]})
		if err != nil {
			return err
		}
		fmt.Printf("%s landed on main as %s.\n", t.ID, t.LandedSHA)
		printDeploy(t.Deploy)
		return nil
	},
}

var deployedCmd = &cobra.Command{
	Use:   "deployed",
	Short: "Tell hopper you deployed your task's landed work",
	Long: `For a repo that lands on main and has a deploy command: tell hopper the
deploy command succeeded after hopper landed. Ben gets the card that closes
the task.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		t, err := callLand(cmd, "deployed", "task.deployed", map[string]any{})
		if err != nil {
			return err
		}
		fmt.Printf("%s is deployed at %s.\n", t.ID, t.LandedSHA)
		printDeploy(t.Deploy)
		return nil
	},
}

var landCmd = &cobra.Command{
	Use:   "land",
	Short: "Check your task's work before you land it on main",
}

var landCheckCmd = &cobra.Command{
	Use:   "check",
	Short: "Check that your rebased work is still the change that was approved",
	Long: `For a repo that lands on main: run it after rebasing onto origin's main and
before the land command. hopper compares the change your committed HEAD
carries with the one approved. When it is the same work, it says to land
it. When the rebase changed the work, it exits non-zero and sends what
changed to the reviewer agent (or to Ben with the agent review off): do not
land or deploy, and end your turn. hopper sends you the land skill again
once the change is approved.`,
	Args: cobra.NoArgs,
	RunE: func(cmd *cobra.Command, _ []string) error {
		var check workflow.LandCheck
		if err := callAgent(cmd, "land check", "task.land_check", map[string]any{}, &check); err != nil {
			return err
		}
		if !check.Approved {
			return errors.New(check.Message)
		}
		fmt.Println(check.Message)
		return nil
	},
}

func callLand(cmd *cobra.Command, command, method string, params map[string]any) (*workflow.Shipped, error) {
	var t workflow.Shipped
	if err := callAgent(cmd, command, method, params, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// printDeploy says which deploy ended the task's shipping, once one has.
func printDeploy(d *store.Deploy) {
	if d == nil {
		return
	}
	fmt.Printf("Deploy %s recorded: %s of %s, attempt %d, at %s. Set `hopper brief set --live` to what is now live, in Ben's words.\n",
		d.ID, d.Kind, d.SHA, d.Attempt, d.At.Format(time.RFC3339))
}

// callAgent calls method as the session the command runs in.
func callAgent(cmd *cobra.Command, command, method string, params map[string]any, result any) error {
	sessionID, err := agentSession(command)
	if err != nil {
		return err
	}
	c, err := daemonClient()
	if err != nil {
		return err
	}
	params["session_id"] = sessionID
	return c.Call(cmd.Context(), method, params, result)
}

func init() {
	landCmd.AddCommand(landCheckCmd)
	rootCmd.AddCommand(landedCmd, deployedCmd, landCmd)
}
