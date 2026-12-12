package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/store"
)

// checksMessage sends the coder the checks of tk that are running, now that
// they are due after deploy d (nil when hopper has none for the attempt).
func checksMessage(tk Ticket, d *store.Deploy, running []store.Check) string {
	var b strings.Builder
	live := "is live"
	if d != nil {
		live = fmt.Sprintf("is live (%s)", deployText(*d))
	}
	fmt.Fprintf(&b, "Validating: %s %s, and these checks are due. Run each against what is live now, then report it:\n"+
		"`hopper validate pass <id> --evidence \"<what you ran and what it showed>\"`, or `hopper validate fail <id> --evidence \"...\"`.\n\n",
		cmpTicket(tk), live)
	for _, c := range running {
		fmt.Fprintf(&b, "- %s: %s\n", c.ID, c.What)
	}
	b.WriteString("\nA failure goes to Ben, who sends the work back to you or accepts it. Once every check due at the deploy is resolved, the retro and the close come. ")
	b.WriteString(liveLine)
	return b.String()
}

// liveLine asks the coder for Live once its work is deployed.
const liveLine = "Set `hopper brief set --live` to what is now live, in Ben's words."

// liveNextLine asks the coder to correct Live and Next once work it shipped
// is sent back.
const liveNextLine = "Update the brief's `--live` to what is live now that it failed, and `--next` to the fix."

// checkingMessage sends the checks that came due on tk, a closed ticket
// reopened to run them, to the coder started for them in a scratch worktree.
func checkingMessage(tk Ticket, d *store.Deploy, running []store.Check) string {
	var b strings.Builder
	after := ""
	if d != nil {
		after = fmt.Sprintf(" after its deploy (%s)", deployText(*d))
	}
	fmt.Fprintf(&b, "Checking: %s is done and was closed, and these checks of it came due%s. Load the `hopper` skill first. "+
		"You are in a scratch worktree at origin/main, not the ticket's branch: change no code, only run the checks. "+
		"Run each against what is live now, then report it:\n"+
		"`hopper validate pass <id> --evidence \"<what you ran and what it showed>\"`, or `hopper validate fail <id> --evidence \"...\"`.\n\n",
		cmpTicket(tk), after)
	for _, c := range running {
		fmt.Fprintf(&b, "- %s: %s\n", c.ID, c.What)
	}
	b.WriteString("\nOnce every check passes, hopper closes the ticket again; nothing else is needed. A failure goes to Ben, who sends the ticket back to be fixed or accepts it.")
	return b.String()
}

// checkSentBackMessage tells the coder Ben sent failed check c back: the
// work needs a fix, shipped as a new deploy, where again runs it.
func checkSentBackMessage(c store.Check, again string) string {
	return fmt.Sprintf("Ben sent back the failed check %s: %s\n\nYour evidence: %s\n\n"+
		"The task is back in coding. Fix it and ship the fix as before: review, then land or merge, and deploy. "+
		"hopper runs the check again as %s after that deploy. %s", c.ID, c.What, c.Evidence, again, liveNextLine)
}

// checkingSentBackMessage tells the coder starting on a done ticket that Ben
// sent back c, a later check of it that failed: the work needs a fix, shipped
// as a new deploy, where again runs it.
func checkingSentBackMessage(c store.Check, again string, others []store.Check) string {
	msg := fmt.Sprintf("This ticket was done and closed, but a later check of it failed, and Ben sent it back to be fixed.\n\n"+
		"The check (%s): %s\nThe evidence: %s\n\n"+
		"Fix it and ship the fix as the code skill says: review, then land or merge, and deploy. "+
		"hopper runs the check again as %s after that deploy.", c.ID, c.What, c.Evidence, again)
	if len(others) > 0 {
		msg += "\n\nThese checks were running with it and had not finished; hopper runs them again after that deploy too:\n"
		for _, o := range others {
			msg += fmt.Sprintf("\n- %s: %s", o.ID, o.What)
		}
	}
	return msg + "\n\n" + liveNextLine
}

// deployText names deploy d: its kind, commit, attempt and time.
func deployText(d store.Deploy) string {
	s := string(d.Kind)
	if d.SHA != "" {
		s += " of " + shortSHA(d.SHA)
	}
	return fmt.Sprintf("%s, attempt %d, %s", s, d.Attempt, d.At.Local().Format("Jan 2 15:04"))
}

func cmpTicket(tk Ticket) string {
	if tk.ID != "" {
		return tk.ID
	}
	return "the work"
}
