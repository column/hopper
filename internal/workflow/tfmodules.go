package workflow

import "strings"

// moduleSources are the source arguments of the module blocks in one
// terraform file: what terraform would load, not what a comment, a string
// or a heredoc mentions. It reads only as much HCL as that needs.
func moduleSources(src string) []string {
	toks := hclTokens(src)
	var sources []string
	depth, module := 0, -1
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		switch {
		case t.kind == tokOpen:
			depth++
		case t.kind == tokClose:
			depth--
			if depth < module {
				module = -1
			}
		case depth == 0 && t.is(tokIdent, "module") && i+2 < len(toks) && toks[i+1].kind == tokString && toks[i+2].kind == tokOpen:
			i += 2
			depth++
			module = depth
		case module == depth && t.is(tokIdent, "source") && i+2 < len(toks) && toks[i+1].kind == tokEquals && toks[i+2].kind == tokString:
			sources = append(sources, toks[i+2].text)
			i += 2
		}
	}
	return sources
}

type tokKind int

const (
	tokIdent tokKind = iota
	tokString
	tokOpen
	tokClose
	tokEquals
	tokOther
)

type token struct {
	kind tokKind
	text string
}

func (t token) is(kind tokKind, text string) bool { return t.kind == kind && t.text == text }

// hclTokens splits HCL into identifiers, quoted strings, braces and equals
// signs, dropping comments and heredocs. A string with an interpolation
// keeps its text raw.
func hclTokens(src string) []token {
	var toks []token
	for i := 0; i < len(src); {
		c := src[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '#' || strings.HasPrefix(src[i:], "//"):
			i = lineEnd(src, i)
		case strings.HasPrefix(src[i:], "/*"):
			end := strings.Index(src[i+2:], "*/")
			if end < 0 {
				return toks
			}
			i += 2 + end + 2
		case c == '"':
			text, end := quoted(src, i)
			toks = append(toks, token{tokString, text})
			i = end
		case strings.HasPrefix(src[i:], "<<"):
			i = heredocEnd(src, i)
		case c == '{':
			toks = append(toks, token{kind: tokOpen})
			i++
		case c == '}':
			toks = append(toks, token{kind: tokClose})
			i++
		case c == '=' && !strings.HasPrefix(src[i:], "=="):
			toks = append(toks, token{kind: tokEquals})
			i++
		case isIdentStart(c):
			j := i + 1
			for j < len(src) && isIdentPart(src[j]) {
				j++
			}
			toks = append(toks, token{tokIdent, src[i:j]})
			i = j
		default:
			toks = append(toks, token{kind: tokOther})
			i++
		}
	}
	return toks
}

func lineEnd(src string, i int) int {
	if n := strings.IndexByte(src[i:], '\n'); n >= 0 {
		return i + n + 1
	}
	return len(src)
}

// quoted reads the string that opens at src[i], skipping any template
// interpolation in it, and returns its text and the index after it.
func quoted(src string, i int) (string, int) {
	var b strings.Builder
	for j := i + 1; j < len(src); j++ {
		switch c := src[j]; {
		case c == '\\' && j+1 < len(src):
			b.WriteByte(src[j+1])
			j++
		case c == '"':
			return b.String(), j + 1
		case (c == '$' || c == '%') && j+1 < len(src) && src[j+1] == '{':
			end := templateEnd(src, j+2)
			b.WriteString(src[j:end])
			j = end - 1
		default:
			b.WriteByte(c)
		}
	}
	return b.String(), len(src)
}

// templateEnd is the index after the } that closes an interpolation whose
// body starts at src[i].
func templateEnd(src string, i int) int {
	depth := 1
	for i < len(src) {
		switch src[i] {
		case '"':
			_, i = quoted(src, i)
			continue
		case '{':
			depth++
		case '}':
			depth--
			if depth == 0 {
				return i + 1
			}
		}
		i++
	}
	return len(src)
}

// heredocEnd is the index after the heredoc that opens at src[i], or after
// the << when it opens none.
func heredocEnd(src string, i int) int {
	j := i + 2
	if j < len(src) && src[j] == '-' {
		j++
	}
	start := j
	for j < len(src) && isIdentPart(src[j]) {
		j++
	}
	marker := src[start:j]
	if marker == "" {
		return i + 2
	}
	for line := lineEnd(src, j); line < len(src); line = lineEnd(src, line) {
		end := lineEnd(src, line)
		if strings.TrimSpace(src[line:end]) == marker {
			return end
		}
	}
	return len(src)
}

func isIdentStart(c byte) bool {
	return c == '_' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
}

func isIdentPart(c byte) bool { return isIdentStart(c) || c == '-' || (c >= '0' && c <= '9') }
