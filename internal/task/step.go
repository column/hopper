package task

// Step is where a ticket is on its one path: todo, coding, shipping,
// validating, done. It is derived, never stored, and plans and chats have
// none.
type Step string

const (
	StepTodo       Step = "todo"
	StepCoding     Step = "coding"
	StepShipping   Step = "shipping"
	StepValidating Step = "validating"
	StepDone       Step = "done"
)

// Steps are the steps in order.
var Steps = []Step{StepTodo, StepCoding, StepShipping, StepValidating, StepDone}

// StepOf is the step of a task in stage, deployed when its current ship
// attempt has a deploy, and validating when a check runs or failed or one
// due at that deploy is still to run. A closed ticket reopened to run a later
// check (checking) is validating. It is "" for a plan or a chat.
func StepOf(kind, stage string, deployed, validating bool) Step {
	if kind != "task" {
		return ""
	}
	switch stage {
	case "queued":
		return StepTodo
	case "coding", "review":
		return StepCoding
	case "checking":
		return StepValidating
	}
	if validating {
		return StepValidating
	}
	if stage == "closed" {
		return StepDone
	}
	if deployed {
		return StepDone
	}
	return StepShipping
}
