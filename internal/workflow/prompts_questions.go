package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/task"
)

// questionAsked is what the coder receives when Ben asks it something from
// the page. He reads the answer there, not in the terminal.
func questionAsked(id, text string) string {
	return fmt.Sprintf(`Ben asks (question %s):

%s

Answer him with hopper answer: write the answer in markdown to a file and run `+"`hopper answer %s --body-file <file>`"+`, or pipe it in. He reads it on the page, not in this terminal, so put the whole answer there: lead with it, then the detail he needs, at most %d characters. Then carry on with the work in your brief.`,
		id, text, id, AnswerLimit)
}

// questionsUnanswered is the reason a turn is kept going when Ben's questions
// that reached the coder have no answer.
func questionsUnanswered(questions []task.Question) string {
	var b strings.Builder
	if len(questions) == 1 {
		b.WriteString("Before you end your turn, answer Ben's question with hopper answer. It is still waiting on the page:")
	} else {
		b.WriteString("Before you end your turn, answer Ben's questions with hopper answer. They are still waiting on the page:")
	}
	for _, q := range questions {
		fmt.Fprintf(&b, "\n\n%s: %s", q.ID, q.Text)
	}
	b.WriteString("\n\nRun `hopper answer <question> --body-file <file>` for each, with the answer in markdown. Then end your turn.")
	return b.String()
}
