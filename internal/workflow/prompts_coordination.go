package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/store"
)

const (
	cardQuoteLimit = 160
	// cardContextLimit leaves the quote room within a question's context.
	cardContextLimit = 300
)

// nudgeText never carries a comment: a comment is a prompt for whoever reads
// it, and the agent reads it in the ticket, where its author is shown.
func nudgeText(ticket string) string {
	return fmt.Sprintf("There is a new comment on %s; read the ticket's comments (hopper ticket) and act if it changes your work.", ticket)
}

func commentCardText(ticket string, notes []store.Note) string {
	authors := commentAuthors(notes)
	switch len(authors) {
	case 1:
		return fmt.Sprintf("%s commented on %s", authors[0], ticket)
	case 2:
		return fmt.Sprintf("%s and %s commented on %s", authors[0], authors[1], ticket)
	default:
		return fmt.Sprintf("%s, %s and %d others commented on %s", authors[0], authors[1], len(authors)-2, ticket)
	}
}

func commentCardContext(ticket string, notes []store.Note, capped bool) string {
	why := "Not sent to the agent."
	if capped {
		why = fmt.Sprintf("Held back: %s's agent was told of new comments %d times in the last hour.", ticket, nudgeCap)
	}
	tail := fmt.Sprintf(" %s Send to the agent queues it; Leave it dismisses it.", why)
	if len(notes) > 1 {
		tail = fmt.Sprintf(" (+%d more) %s Send to the agent queues them; Leave it dismisses them.", len(notes)-1, why)
	}
	quote := strings.Join(strings.Fields(notes[0].Body), " ")
	room := min(cardQuoteLimit, cardContextLimit-len([]rune(tail))-2)
	if runes := []rune(quote); len(runes) > room {
		quote = string(runes[:room-1]) + "…"
	}
	return "“" + quote + "”" + tail
}

// notesSent is what the agent receives when Ben sends it comments hopper
// held back.
func notesSent(ticket string, notes []store.Note) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Ben sent you %s from Linear that hopper held back:", plural(len(notes), "a comment", "comments"))
	for _, n := range notes {
		author := n.Author
		if author == "" {
			author = "Someone"
		}
		fmt.Fprintf(&b, "\n\n%s commented on %s", author, ticket)
		if n.URL != "" {
			fmt.Fprintf(&b, " (%s)", n.URL)
		}
		fmt.Fprintf(&b, ":\n%s", strings.TrimSpace(n.Body))
	}
	return b.String()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return fmt.Sprintf("%d %s", n, many)
}
