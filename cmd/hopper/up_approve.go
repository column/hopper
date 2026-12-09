package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/run"
)

const (
	pollInterval   = 500 * time.Millisecond
	reportDeadline = 30 * time.Second
)

var upApproveCmd = &cobra.Command{
	Use:   "approve [<run>]",
	Short: "Show a run exactly as it will execute, and approve, step through or deny it",
	Long: `Show a run as the running hopper up composed and resolved it: for each step
the account, role and region or the cluster and namespace, and the exact
argument list. Then approve it all, step through it one step at a time, or
deny it with a reason. The approval carries the digest of what was shown, and
hopper up refuses it if the run would now compose or resolve differently.

Steps run on this laptop, and their output is printed as each ends. Without
a run ID, lists the runs waiting on you.`,
	Args: cobra.MaximumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		home, err := homeDir()
		if err != nil {
			return err
		}
		page, err := openPage(home)
		if err != nil {
			return err
		}
		if len(args) == 0 {
			return listWaitingRuns(cmd.Context(), page)
		}
		return approveRun(cmd.Context(), page, args[0], bufio.NewReader(os.Stdin))
	},
}

// pageClient calls the running hopper up's local endpoints as its page does,
// with the launch secret from up.json, which only this user can read.
type pageClient struct {
	origin string
	secret string
	http   *http.Client
}

func openPage(home string) (*pageClient, error) {
	path := filepath.Join(home, upStateFile)
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, errors.New("hopper up is not running; start it first")
	}
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	var state upState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, fmt.Errorf("decode %s: %w", path, err)
	}
	u, err := url.Parse(state.URL)
	if err != nil {
		return nil, fmt.Errorf("parse the page URL in %s: %w", path, err)
	}
	secret := u.Query().Get("key")
	if secret == "" {
		return nil, fmt.Errorf("%s has no launch secret", path)
	}
	return &pageClient{origin: u.Scheme + "://" + u.Host, secret: secret, http: &http.Client{Timeout: time.Minute}}, nil
}

func (p *pageClient) call(
	ctx context.Context,
	method, path string,
	body, out any,
) error {
	var reader io.Reader
	if body != nil {
		data, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode %s: %w", path, err)
		}
		reader = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.origin+path, reader)
	if err != nil {
		return fmt.Errorf("new request %s %s: %w", method, path, err)
	}
	req.AddCookie(&http.Cookie{Name: "hopper_up", Value: p.secret})
	if body != nil {
		req.Header.Set("Origin", p.origin)
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := p.http.Do(req)
	if err != nil {
		return fmt.Errorf("reach hopper up at %s: %w", p.origin, err)
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("read %s %s: %w", method, path, err)
	}
	if resp.StatusCode != http.StatusOK {
		var apiErr api.Error
		if json.Unmarshal(data, &apiErr) == nil && apiErr.Message != "" {
			return &apiErr
		}
		return fmt.Errorf("%s %s: %d %s", method, path, resp.StatusCode, strings.TrimSpace(string(data)))
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode %s %s: %w", method, path, err)
	}
	return nil
}

func (p *pageClient) run(ctx context.Context, id string) (approve.RunStatus, error) {
	var st approve.RunStatus
	err := p.call(ctx, http.MethodGet, "/api/runs/"+url.PathEscape(id), nil, &st)
	return st, err
}

func listWaitingRuns(ctx context.Context, page *pageClient) error {
	var runs []approve.RunStatus
	if err := page.call(ctx, http.MethodGet, "/api/runs", nil, &runs); err != nil {
		return err
	}
	waiting := slices.DeleteFunc(runs, func(st approve.RunStatus) bool { return st.Next == 0 })
	if len(waiting) == 0 {
		fmt.Println("No runs are waiting on you.")
		return nil
	}
	for _, st := range waiting {
		fmt.Printf("%s  step %d of %d on %s, raised %s ago: %s\n", st.ID, st.Next, len(st.Steps), st.Site, age(st.CreatedAt), st.Reason)
	}
	fmt.Println("\nhopper up approve <run> shows one and asks what to do.")
	return nil
}

func approveRun(
	ctx context.Context,
	page *pageClient,
	id string,
	in *bufio.Reader,
) error {
	st, err := page.run(ctx, id)
	if err != nil {
		return err
	}
	printRunStatus(st)
	if st.Next == 0 {
		fmt.Println("\nNo step is waiting on you.")
		return nil
	}
	if st.Problem != "" {
		fmt.Printf("\nThis run cannot be approved: %s\n", st.Problem)
		return askDeny(ctx, page, st, in, "Deny it? [d]eny / [N]o, leave it pending: ")
	}
	prompt := fmt.Sprintf("\nRun all %d steps? [y]es / [s]tep through / [d]eny / [N]o, leave it pending: ", len(st.Steps)-st.Next+1)
	if st.Next > 1 || len(st.Steps) == 1 {
		prompt = fmt.Sprintf("\nRun step %d? [y]es / [d]eny / [N]o, leave it pending: ", st.Next)
	}
	stepOnly := st.Next > 1
	for {
		answer, err := askChoice(in, prompt)
		if err != nil {
			return err
		}
		switch answer {
		case "y", "yes":
		case "s", "step":
			stepOnly = true
		case "d", "deny":
			return deny(ctx, page, st, in)
		default:
			fmt.Println("Left pending.")
			return nil
		}
		if st, err = approveAndFollow(ctx, page, st, stepOnly); err != nil {
			return err
		}
		if st.Next == 0 {
			return awaitReported(ctx, page, st)
		}
		fmt.Printf("\nStep %d, %s:\n", st.Next, st.Steps[st.Next-1].Action)
		printStepCommand(st.Steps[st.Next-1])
		prompt = fmt.Sprintf("\nRun step %d? [y]es / [d]eny / [N]o, stop here: ", st.Next)
	}
}

func approveAndFollow(
	ctx context.Context,
	page *pageClient,
	st approve.RunStatus,
	stepOnly bool,
) (approve.RunStatus, error) {
	body := map[string]any{"digest": st.Digest, "step": stepOnly}
	if err := page.call(ctx, http.MethodPost, "/api/runs/"+url.PathEscape(st.ID)+"/approve", body, &st); err != nil {
		return st, err
	}
	printed := map[int]approve.StepState{}
	toldToStart := false
	for {
		if !toldToStart && st.Site == run.SiteBastion && waitingToStart(st) {
			fmt.Println("\nWaiting for the bastion. If it is not up, start it in the page: one PIN and one touch.")
			toldToStart = true
		}
		for _, ss := range st.Steps {
			if printed[ss.Step] == ss.State || ss.State == approve.StepAwaiting || ss.State == approve.StepApproved {
				continue
			}
			printed[ss.Step] = ss.State
			printStepProgress(ss)
		}
		if !executing(st) {
			return st, nil
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(pollInterval):
		}
		var err error
		if st, err = page.run(ctx, st.ID); err != nil {
			return st, err
		}
	}
}

func waitingToStart(st approve.RunStatus) bool {
	return slices.ContainsFunc(st.Steps, func(ss approve.StepStatus) bool { return ss.State == approve.StepApproved }) &&
		!slices.ContainsFunc(st.Steps, func(ss approve.StepStatus) bool { return ss.State == approve.StepRunning })
}

func executing(st approve.RunStatus) bool {
	return slices.ContainsFunc(st.Steps, func(ss approve.StepStatus) bool {
		return ss.State == approve.StepApproved || ss.State == approve.StepRunning
	})
}

func askDeny(
	ctx context.Context,
	page *pageClient,
	st approve.RunStatus,
	in *bufio.Reader,
	prompt string,
) error {
	answer, err := askChoice(in, prompt)
	if err != nil {
		return err
	}
	if answer != "d" && answer != "deny" {
		fmt.Println("Left pending.")
		return nil
	}
	return deny(ctx, page, st, in)
}

func deny(
	ctx context.Context,
	page *pageClient,
	st approve.RunStatus,
	in *bufio.Reader,
) error {
	reason, err := ask(in, "Reason, for the agent: ")
	if err != nil {
		return err
	}
	step := st.Next
	body := map[string]any{"reason": reason}
	if err := page.call(ctx, http.MethodPost, "/api/runs/"+url.PathEscape(st.ID)+"/deny", body, &st); err != nil {
		return err
	}
	fmt.Printf("Denied step %d.\n", step)
	return awaitReported(ctx, page, st)
}

// awaitReported waits briefly for the daemon to accept every step's latest
// state, which is what sends the result to the agent.
func awaitReported(
	ctx context.Context,
	page *pageClient,
	st approve.RunStatus,
) error {
	deadline := time.Now().Add(reportDeadline)
	for {
		if !slices.ContainsFunc(st.Steps, func(ss approve.StepStatus) bool { return !ss.Reported && ss.RunID != "" && decided(ss) }) {
			fmt.Println("Reported to the daemon, which sends the result to the agent.")
			return nil
		}
		if time.Now().After(deadline) {
			fmt.Println("Not reported to the daemon yet; hopper up keeps trying, and the agent gets the result once it is.")
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(pollInterval):
		}
		var err error
		if st, err = page.run(ctx, st.ID); err != nil {
			return err
		}
	}
}

// decided reports whether this laptop has an entry for the step; steps the
// daemon skipped are not the laptop's to report.
func decided(ss approve.StepStatus) bool {
	return !ss.StartedAt.IsZero() || !ss.EndedAt.IsZero()
}

func ask(in *bufio.Reader, prompt string) (string, error) {
	fmt.Print(prompt)
	line, err := in.ReadString('\n')
	if err != nil && (!errors.Is(err, io.EOF) || line == "") {
		return "", fmt.Errorf("read the answer: %w", err)
	}
	return strings.TrimSpace(line), nil
}

func askChoice(in *bufio.Reader, prompt string) (string, error) {
	answer, err := ask(in, prompt)
	return strings.ToLower(answer), err
}

func printRunStatus(st approve.RunStatus) {
	fmt.Printf("Run %s on %s for task %s, raised %s ago by %s\n", st.ID, st.Site, st.TaskID, age(st.CreatedAt), st.SessionID)
	fmt.Printf("Reason:   %s\n", st.Reason)
	fmt.Printf("Evidence: %s\n", st.Evidence)
	if st.Expected != "" {
		fmt.Printf("Expected: %s\n", st.Expected)
	}
	for _, ss := range st.Steps {
		fmt.Printf("\nStep %d, %s %s", ss.Step, ss.Tool, ss.Action)
		if ss.State != approve.StepAwaiting {
			fmt.Printf(" (%s)", ss.State)
		}
		fmt.Println()
		printStepCommand(ss)
	}
	if st.Digest != "" {
		fmt.Printf("\nDigest %s\n", st.Digest)
	}
	if st.Warning != "" {
		fmt.Printf("\nWarning: %s\n", st.Warning)
	}
}

func printStepCommand(ss approve.StepStatus) {
	if ss.Resolved != nil {
		fmt.Printf("  %s\n", describeResolved(ss.Tool, *ss.Resolved))
	}
	fmt.Printf("  %s\n", run.FormatArgv(ss.Argv))
	for _, name := range slices.Sorted(maps.Keys(ss.Capture)) {
		fmt.Printf("  captures {{%s}} from %q\n", name, ss.Capture[name])
	}
}

func printStepProgress(ss approve.StepStatus) {
	if ss.State == approve.StepRunning {
		fmt.Printf("\nStep %d running: %s\n", ss.Step, run.FormatArgv(ss.Argv))
		return
	}
	line := fmt.Sprintf("Step %d %s", ss.Step, ss.State)
	if ss.ExitCode != nil {
		line += fmt.Sprintf(", exit %d", *ss.ExitCode)
	}
	if !ss.StartedAt.IsZero() && !ss.EndedAt.IsZero() {
		line += " after " + ss.EndedAt.Sub(ss.StartedAt).Round(time.Millisecond).String()
	}
	fmt.Println(line)
	if ss.Summary != "" {
		fmt.Printf("    %s\n", strings.ReplaceAll(ss.Summary, "\n", "\n    "))
	}
	if ss.OutputDir != "" {
		fmt.Printf("  full output: %s\n", ss.OutputDir)
	}
}

func init() {
	upCmd.AddCommand(upApproveCmd)
}
