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
	b.WriteString("\nA failure goes to Ben, who sends the work back to you or accepts it. Once every check due at the deploy is resolved, the retro and the close come.")
	return b.String()
}

// checkSentBackMessage tells the coder Ben sent failed check c back: the
// work needs a fix, shipped as a new deploy, where again runs it.
func checkSentBackMessage(c store.Check, again string) string {
	return fmt.Sprintf("Ben sent back the failed check %s: %s\n\nYour evidence: %s\n\n"+
		"The task is back in coding. Fix it and ship the fix as before: review, then land or merge, and deploy. "+
		"hopper runs the check again as %s after that deploy.", c.ID, c.What, c.Evidence, again)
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
