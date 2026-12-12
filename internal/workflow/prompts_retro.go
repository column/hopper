package workflow

import "fmt"

// retroMessage asks the coder for the task's retro once its work has landed
// or merged, and says where its follow-ups go.
func retroMessage(tk Ticket, route retroRoute) string {
	followUps := "Follow-ups: this task has no parent to file them under, so say them in your reply."
	switch {
	case route.plan != "":
		followUps = fmt.Sprintf("Follow-ups: %s is a ticket of the plan %s, so send each to its agent with `hopper plan suggest`.", tk.ID, route.plan)
	case route.parent != "":
		followUps = fmt.Sprintf("Follow-ups: `hopper retro follow-up`. They come to Ben on one card, which files them under %s.", route.parent)
	}
	ends := "hopper holds Ben's close card until this turn ends"
	hopper := "They come to Ben on one card, which files them in the hopper project."
	if route.plan != "" {
		ends = "hopper closes the ticket once this turn ends"
		hopper = "hopper files them in the hopper project's Backlog once this turn ends."
	}
	return fmt.Sprintf(`%s

The work is done: %s. %s
About hopper: `+"`hopper retro hopper`"+`. %s
Nothing is a fine answer. %s`, useSkill("retro", tk), ends, followUps, hopper, liveLine)
}
