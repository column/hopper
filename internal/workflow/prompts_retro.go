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
	return fmt.Sprintf(`%s

The work is done: hopper holds Ben's close card until this turn ends. %s
About hopper: `+"`hopper retro hopper`"+`. They come to Ben on one card, which files them in the hopper project.
Nothing is a fine answer.`, useSkill("retro", tk), followUps)
}
