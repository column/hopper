package pr

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Markers the bots leave in the comments they write.
const (
	markLinearLinkback = "<!-- linear-linkback -->"
	markCodexSummary   = "<!-- codex-pull-request-review-summary -->"
	markCodexReceipt   = "<!-- codex-review-receipt:v1 -->"
	markCodexFinding   = "<!-- codex-code-review-finding:v1 -->"
)

// CodexAuthor names Codex's comments, in place of its GitHub app's login.
const CodexAuthor = "Codex"

// CodexNoFindings is the quiet note a Codex review with no findings leaves.
const CodexNoFindings = "Codex: no findings"

var (
	htmlComment = regexp.MustCompile(`(?s)<!--.*?-->`)
	codexState  = regexp.MustCompile(`(?s)<!--\s*codex-review-state:v1\s+(\{.*?\})\s*-->`)
	codexBadge  = regexp.MustCompile(`\*\*<sub><sub>!\[(P\d) Badge\]\([^)\s]*\)</sub></sub>\s*(.*?)\*\*`)
	codexFooter = regexp.MustCompile(`(?m)^\s*Useful\? React with 👍 / 👎\.?\s*$`)
)

// triage decides how a comment reaches Ben. A bot's chatter, and any app's
// comment that isn't on a line of code, is dropped, a
// Codex review with no findings is a quiet comment, and a Codex finding is
// its priority, title and text. Every comment kept is turned into markdown.
// A bot's marker counts only where the bot puts it, so a person quoting one
// is not taken for the bot.
func triage(c Comment) (Comment, bool) {
	body := strings.TrimSpace(c.Body)
	switch {
	case strings.HasPrefix(body, markLinearLinkback), codexReceipt(body):
		return c, false
	case strings.HasPrefix(body, markCodexSummary):
		if !codexClean(c.Body) {
			// Codex's findings arrive as line comments; a summary is only
			// worth a note when it says there are none.
			return c, false
		}
		c.Author, c.Body, c.Quiet = CodexAuthor, CodexNoFindings, true
	case strings.HasSuffix(body, markCodexFinding):
		c.Author, c.Body = CodexAuthor, codexFinding(c.Body)
	case c.bot && c.Path == "":
		// Another app's comment on the PR, such as a preview link or a
		// plan's result, asks nothing; a line comment points at code.
		return c, false
	}
	c.Body = Markdown(c.Body)
	return c, c.Body != ""
}

// codexClean reports whether a Codex review summary says its completed review
// found nothing, and no security review found anything.
func codexClean(body string) bool {
	m := codexState.FindStringSubmatch(body)
	if m == nil {
		return false
	}
	type review struct {
		Status         string `json:"status"`
		HasAnyFindings *bool  `json:"has_any_findings"`
	}
	var st struct {
		Code     review `json:"code_review"`
		Security review `json:"security_review"`
	}
	if json.Unmarshal([]byte(m[1]), &st) != nil {
		return false
	}
	return st.Code.Status == "completed" && st.Code.HasAnyFindings != nil && !*st.Code.HasAnyFindings &&
		(st.Security.HasAnyFindings == nil || !*st.Security.HasAnyFindings)
}

// codexFinding is a Codex line comment as "P2: title" and its text, without
// the badge image, the feedback footer and the markers.
func codexFinding(body string) string {
	body = htmlComment.ReplaceAllString(body, "")
	body = codexBadge.ReplaceAllString(body, "$1: $2")
	body = codexFooter.ReplaceAllString(body, "")
	return strings.TrimSpace(body)
}

// codexReceipt reports whether a review's body is Codex's receipt, which says
// only that its findings are the review's line comments.
func codexReceipt(body string) bool {
	return strings.HasPrefix(strings.TrimSpace(body), markCodexReceipt)
}
