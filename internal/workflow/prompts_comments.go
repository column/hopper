package workflow

import (
	"fmt"
	"strings"

	"github.com/column/hopper/internal/store"
)

// quoteShown bounds how much of a thread's quote its message repeats.
const quoteShown = 600

// threadText is one thread, or one reply of Ben's, in a comments message.
type threadText struct {
	ID    string
	Place string
	Quote string
	Body  string
	Reply bool
}

const replyCommand = `hopper thread reply <id> "<text>"`

// commentsMessage carries a batch of Ben's comments from round of his review
// of the diff to the coder.
func commentsMessage(round int, threads []threadText) string {
	intro := fmt.Sprintf("Ben reviewed your work (round %d) and left comments.", round)
	outro := "Make the changes, reply to every thread, then end your turn: hopper takes the work back to Ben. Do not commit or push."
	return commentsText(intro, outro, threads)
}

// reviewComments carries Ben's comments on a review an agent raised.
func reviewComments(id string, threads []threadText) string {
	intro := fmt.Sprintf("Ben commented on your review %s.", id)
	outro := "Reply to every thread, then carry on. Raise `hopper review` again when the work is ready for him."
	return commentsText(intro, outro, threads)
}

func commentsText(intro, outro string, threads []threadText) string {
	var b strings.Builder
	b.WriteString(intro + " Reply to each thread with `" + replyCommand + "` (at most 2000 characters), " +
		"saying what you changed or why you did not.\n")
	for _, t := range threads {
		b.WriteString("\n")
		if t.Reply {
			fmt.Fprintf(&b, "Thread %s, Ben replied:\n%s\n", t.ID, t.Body)
			continue
		}
		fmt.Fprintf(&b, "Thread %s on %s:\n", t.ID, t.Place)
		if q := strings.TrimSpace(t.Quote); q != "" {
			if len([]rune(q)) > quoteShown {
				q = string([]rune(q)[:quoteShown]) + "…"
			}
			for line := range strings.SplitSeq(q, "\n") {
				b.WriteString("> " + line + "\n")
			}
		}
		b.WriteString(t.Body + "\n")
	}
	b.WriteString("\n" + outro)
	return b.String()
}

// place says where a thread is, the way the coder finds it.
func place(doc *store.Doc, a store.Anchor) string {
	lines := fmt.Sprintf("lines %d-%d", a.From, a.To)
	if a.From == a.To {
		lines = fmt.Sprintf("line %d", a.From)
	}
	switch doc.Kind {
	case store.DocDiff:
		if a.From == 0 && a.File == "" {
			return "the whole diff"
		}
		if a.From == 0 {
			return a.File + ", the whole file"
		}
		side := "new"
		if a.Side == "old" {
			side = "old"
		}
		return fmt.Sprintf("%s, %s of the %s file", a.File, lines, side)
	case store.DocMarkdown:
		return fmt.Sprintf("%s (doc %s), %s", docName(doc), doc.ID, lines)
	default:
		return fmt.Sprintf("%s (doc %s)", docName(doc), doc.ID)
	}
}

func docName(doc *store.Doc) string {
	if doc.Title != "" {
		return fmt.Sprintf("%q", doc.Title)
	}
	return "the " + string(doc.Kind)
}

// threadsUnanswered is the reason a coder's turn is kept going once while
// Ben's threads wait for replies.
func threadsUnanswered(ids []string) string {
	return fmt.Sprintf("Ben's threads %s have no reply yet. Reply to each with `%s`, then end your turn.",
		strings.Join(ids, ", "), replyCommand)
}
