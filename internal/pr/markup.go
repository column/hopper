package pr

import (
	"regexp"
	"strings"
)

var (
	fenceLine = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")
	// codeOrComment is a code span, kept as written, or an HTML comment,
	// dropped: whichever starts first, so neither hides inside the other.
	codeOrComment = regexp.MustCompile("(?s)(`[^`\n]*`)|<!--.*?-->")
	summaryTag    = regexp.MustCompile(`(?is)<summary[^>]*>(.*?)</summary>`)
	anchorTag     = regexp.MustCompile(`(?is)<a\s[^>]*?href\s*=\s*["']([^"']+)["'][^>]*>(.*?)</a>`)
	strongTag     = regexp.MustCompile(`(?i)</?(strong|b)>`)
	emTag         = regexp.MustCompile(`(?i)</?(em|i)>`)
	codeTag       = regexp.MustCompile(`(?i)</?code>`)
	breakTag      = regexp.MustCompile(`(?i)<br\s*/?>`)
	blockTag      = regexp.MustCompile(`(?i)</?p>|</?div[^>]*>|<hr\s*/?>`)
	htmlTag       = regexp.MustCompile(`(?i)</?(a|abbr|blockquote|details|del|div|g-emoji|h[1-6]|img|ins|kbd|li|ol|p|picture|pre|relative-time|s|samp|source|span|sub|summary|sup|table|tbody|td|th|thead|tr|tt|u|ul)(\s[^<>]*)?/?>`)
	blankLines    = regexp.MustCompile(`\n[ \t]*\n(?:[ \t]*\n)+`)
)

// Markdown is a GitHub comment as markdown: HTML comments are dropped, and
// the HTML GitHub renders (details, summary, links, bold, breaks) becomes
// markdown or is dropped for its text. Code spans and fenced blocks are kept
// as written. HTML entities are left for the page to show, so the page can
// convert a note again without losing escaped markup.
func Markdown(body string) string {
	body = strings.ReplaceAll(body, "\r\n", "\n")
	var out, prose []string
	flush := func() {
		if len(prose) > 0 {
			out = append(out, markdownProse(strings.Join(prose, "\n")))
			prose = nil
		}
	}
	// fence is the open fence's delimiter; a fence of the same character at
	// least as long closes it.
	fence := ""
	for line := range strings.SplitSeq(body, "\n") {
		m := fenceLine.FindStringSubmatch(line)
		switch {
		case fence == "" && m != nil:
			flush()
			fence = m[1]
			out = append(out, line)
		case fence != "":
			if m != nil && m[1][0] == fence[0] && len(m[1]) >= len(fence) && strings.TrimSpace(line[len(m[0]):]) == "" {
				fence = ""
			}
			out = append(out, line)
		default:
			prose = append(prose, line)
		}
	}
	flush()
	return strings.Trim(strings.Join(out, "\n"), "\n")
}

// markdownProse drops the HTML comments in prose and converts its HTML,
// outside its code spans, then folds runs of blank lines into one.
func markdownProse(s string) string {
	var b strings.Builder
	at := 0
	for _, m := range codeOrComment.FindAllStringSubmatchIndex(s, -1) {
		b.WriteString(markdownHTML(s[at:m[0]]))
		if m[2] >= 0 {
			b.WriteString(s[m[0]:m[1]])
		}
		at = m[1]
	}
	b.WriteString(markdownHTML(s[at:]))
	return blankLines.ReplaceAllString(b.String(), "\n\n")
}

func markdownHTML(s string) string {
	s = summaryTag.ReplaceAllStringFunc(s, func(m string) string {
		inner := strings.TrimSpace(markdownHTML(summaryTag.FindStringSubmatch(m)[1]))
		if inner == "" {
			return "\n"
		}
		if !strings.HasPrefix(inner, "**") {
			inner = "**" + inner + "**"
		}
		return "\n" + inner + "\n\n"
	})
	s = anchorTag.ReplaceAllStringFunc(s, func(m string) string {
		sub := anchorTag.FindStringSubmatch(m)
		text := strings.TrimSpace(htmlTag.ReplaceAllString(sub[2], ""))
		if text == "" {
			text = sub[1]
		}
		return "[" + text + "](" + sub[1] + ")"
	})
	s = strongTag.ReplaceAllString(s, "**")
	s = emTag.ReplaceAllString(s, "*")
	s = codeTag.ReplaceAllString(s, "`")
	s = breakTag.ReplaceAllString(s, "  \n")
	s = blockTag.ReplaceAllString(s, "\n\n")
	return htmlTag.ReplaceAllString(s, "")
}
