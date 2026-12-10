package workflow

import (
	"fmt"
)

// questionAsked is what the coder receives when Ben asks it something from
// the page. He reads the answer there, not in the terminal.
func questionAsked(id, text string) string {
	return fmt.Sprintf("Ben asks (question %s):\n\n%s", id, text)
}
