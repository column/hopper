package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/task"
)

// questionAsked is what the coder receives when Ben asks it something from
// the page. He reads the answer there, not in the terminal.
func questionAsked(id, text string) string {
	return fmt.Sprintf("Ben asks (question %s):\n\n%s", id, text)
}

// questionsUnanswered is the reason a turn is kept going when Ben's questions
// that reached the coder have no answer.
func questionsUnanswered(questions []task.Question) string {
	var b strings.Builder
	b.WriteString("Before you end your turn, answer Ben's question")
	if len(questions) > 1 {
		b.WriteString("s")
	}
	b.WriteString(" with `hopper answer <id> --body-file <file>`:")
	for _, q := range questions {
		fmt.Fprintf(&b, "\n\n%s: %s", q.ID, q.Text)
	}
	return b.String()
}
