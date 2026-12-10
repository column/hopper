package harness

import "strings"

// DialogOnScreen names the dialog a session's screen shows, which it waits
// at until someone answers it, or returns "".
func DialogOnScreen(screen string) string {
	// Claude Code 2.1's trust dialog offers "Yes, I trust this folder and its repository".
	if strings.Contains(screen, "Yes, I trust this folder") {
		return "Claude Code's folder trust dialog"
	}
	return ""
}
