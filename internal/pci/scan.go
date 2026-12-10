package pci

import (
	"bytes"
	"regexp"
	"strings"
	"sync"
)

// Withheld is what the daemon is told in place of a summary the tripwire
// caught.
const Withheld = "output withheld on the laptop: it looks like it holds a card number or a credential. Ben can read it there."

var (
	digitRun = regexp.MustCompile(`[0-9]+`)
	// digitChain is digit groups joined by single spaces or dashes, the way
	// a card number is printed in groups.
	digitChain = regexp.MustCompile(`[0-9]+(?:[ -][0-9]+)+`)
	awsKeyID   = regexp.MustCompile(`(?:^|[^A-Z0-9])(?:AKIA|ASIA)[A-Z0-9]{16}(?:[^A-Z0-9]|$)`)
	pemBlock   = regexp.MustCompile(`-----(?:BEGIN|END) [A-Z0-9 ]+-----`)
	bearer     = regexp.MustCompile(`(?i)\bbearer\s+[A-Za-z0-9._~+/-]{16,}`)
	jwt        = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{8,}\.eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}`)
)

// Scan is the output tripwire, a second line behind the class tables. It
// reports what kind of secret text looks like it holds, never the text: a
// 13 to 19 digit run or grouped number that passes Luhn, an AWS access key
// ID, a PEM block's first or last line, or a bearer token.
func Scan(text string) (string, bool) {
	return scan(text, true)
}

// scan is Scan over text that may go on when it is not final: a card number
// or key ID running to its end waits for the next write, since more
// characters can make it something else.
func scan(text string, final bool) (string, bool) {
	switch {
	case hasCardNumber(text, final):
		return "a card number", true
	case hasAWSKeyID(text, final):
		return "an AWS access key ID", true
	case pemBlock.MatchString(text):
		return "a PEM block", true
	case bearer.MatchString(text), jwt.MatchString(text):
		return "a bearer token", true
	}
	return "", false
}

func hasCardNumber(text string, final bool) bool {
	open := func(end int) bool { return !final && end == len(text) }
	for _, m := range digitRun.FindAllStringIndex(text, -1) {
		if !open(m[1]) && isCardNumber(text[m[0]:m[1]]) {
			return true
		}
	}
	for _, m := range digitChain.FindAllStringIndex(text, -1) {
		groups := strings.FieldsFunc(text[m[0]:m[1]], func(r rune) bool { return r == ' ' || r == '-' })
		if open(m[1]) {
			groups = groups[:len(groups)-1]
		}
		for i := range groups {
			if groupedCard(groups[i:]) {
				return true
			}
		}
	}
	return false
}

func hasAWSKeyID(text string, final bool) bool {
	for _, m := range awsKeyID.FindAllStringIndex(text, -1) {
		if last := text[m[1]-1]; final || m[1] < len(text) || !isUpperOrDigit(last) {
			return true
		}
	}
	return false
}

func isUpperOrDigit(c byte) bool {
	return c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
}

// groupedCard reports whether a card number starts the groups: a group of
// four, then groups of four or more, ending in any group, 13 to 19 digits
// in all.
func groupedCard(groups []string) bool {
	if len(groups[0]) != 4 {
		return false
	}
	digits := groups[0]
	for _, g := range groups[1:] {
		digits += g
		if isCardNumber(digits) {
			return true
		}
		if len(g) < 4 || len(digits) >= 19 {
			return false
		}
	}
	return false
}

func isCardNumber(digits string) bool {
	return len(digits) >= 13 && len(digits) <= 19 && luhn(digits)
}

func luhn(digits string) bool {
	sum := 0
	for i := range len(digits) {
		d := int(digits[len(digits)-1-i] - '0')
		if i%2 == 1 {
			d *= 2
			if d > 9 {
				d -= 9
			}
		}
		sum += d
	}
	return sum%10 == 0
}

// scanOverlap is how much of the stream a Scanner keeps between writes, so
// a secret split across writes is still seen whole.
const scanOverlap = 4096

// maxPrintedCard is the longest a printed card number runs: 19 digits and a
// separator between each.
const maxPrintedCard = 37

// Scanner runs Scan over a whole output stream as it is written, before
// any of it is cut to a summary. Once it finds something it stays found.
type Scanner struct {
	mu     sync.Mutex
	window []byte
	found  string
}

func (s *Scanner) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.found != "" {
		return len(p), nil
	}
	s.window = append(s.window, p...)
	if what, hit := scan(string(s.window), false); hit {
		s.found, s.window = what, nil
		return len(p), nil
	}
	if len(s.window) > scanOverlap {
		s.window = bytes.Clone(trimCut(s.window[len(s.window)-scanOverlap:]))
	}
	return len(p), nil
}

// trimCut drops what is left of a number cut at the start of the window,
// so its tail is not taken for a card number of its own. It drops at most
// the longest printed card number, so a number that starts later is kept.
func trimCut(kept []byte) []byte {
	for i := 0; i < maxPrintedCard && len(kept) > 0; i++ {
		if c := kept[0]; (c < '0' || c > '9') && c != ' ' && c != '-' {
			break
		}
		kept = kept[1:]
	}
	return kept
}

// Close scans what is left as the end of the stream.
func (s *Scanner) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if what, hit := scan(string(s.window), true); s.found == "" && hit {
		s.found = what
	}
	s.window = nil
	return nil
}

// Found reports what the stream looked like it held, if anything.
func (s *Scanner) Found() (string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.found, s.found != ""
}
