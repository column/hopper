package harness

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
)

var ErrCodexConfigUnsafe = errors.New("hopper cannot safely edit this Codex config")

// TrustCodex marks dir as trusted in $CODEX_HOME/config.toml, as tape does,
// so Codex does not stop at its directory trust screen before SessionStart.
// The resolved path is trusted too when dir runs through a symlink.
func TrustCodex(_ context.Context, dir string) error {
	codexHome, err := CodexHome()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(codexHome, 0o700); err != nil {
		return fmt.Errorf("create %s: %w", codexHome, err)
	}
	dirs := []string{dir}
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && resolved != dir {
		dirs = append(dirs, resolved)
	}
	return TrustCodexFolders(filepath.Join(codexHome, "config.toml"), dirs...)
}

// TrustCodexFolders gives each dir a [projects."<dir>"] table with
// trust_level = "trusted" in the Codex config at path. There is no TOML
// parser here: an existing table for the dir has its trust_level line set or
// added, a missing one is appended, and every other byte is kept. A file
// that names the dir in any other way, or holds projects as an inline table,
// is refused rather than guessed at.
func TrustCodexFolders(path string, dirs ...string) error {
	lock, err := os.OpenFile(path+".hopper-lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("open lock for %s: %w", path, err)
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("lock %s: %w", path, err)
	}

	perm := os.FileMode(0o600)
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return fmt.Errorf("read %s: %w", path, err)
	default:
		if info, err := os.Stat(path); err == nil {
			perm = info.Mode().Perm()
		}
	}
	out := string(data)
	for _, dir := range dirs {
		if out, err = trustProject(out, dir); err != nil {
			return fmt.Errorf("trust %s in %s: %w", dir, path, err)
		}
	}
	if out == string(data) {
		return nil
	}
	return writeFileAtomic(path, []byte(out), perm)
}

// trustProject returns config with dir's project table trusted. Table
// headers and keys are parsed as TOML dotted keys, so whitespace and either
// string form match. A header that may name projects but does not parse, an
// array of projects tables, projects as an inline table, or the dir named
// anywhere but its own [projects."<dir>"] header is refused.
func trustProject(config, dir string) (string, error) {
	lines := strings.SplitAfter(config, "\n")
	own := []string{"projects", dir}
	header, trust, depth := -1, -1, 0
	var table []string
	var trustValue string
	for i, l := range tomlLines(lines) {
		if !l.code {
			continue
		}
		text := strings.TrimSpace(stripComment(l.text))
		if depth > 0 {
			depth += bracketDepth(text)
			continue
		}
		if strings.HasPrefix(text, "[") {
			keys, array, ok := parseHeader(text)
			switch {
			case !ok && (strings.Contains(text, "projects") || strings.Contains(text, `\`)):
				return "", fmt.Errorf("%w: cannot read the table header %q", ErrCodexConfigUnsafe, text)
			case !ok:
				table = nil
				continue
			case array && keys[0] == "projects":
				return "", fmt.Errorf("%w: projects is an array of tables", ErrCodexConfigUnsafe)
			case slices.Equal(keys, own):
				if header >= 0 {
					return "", fmt.Errorf("%w: the project's table appears twice", ErrCodexConfigUnsafe)
				}
				header = i
			}
			table = keys
			continue
		}
		keys, rest, ok := parseKey(text)
		if !ok || !strings.HasPrefix(rest, "=") {
			continue
		}
		value := strings.TrimSpace(rest[1:])
		depth = bracketDepth(value)
		full := append(slices.Clone(table), keys...)
		switch {
		case slices.Equal(full, []string{"projects"}):
			return "", fmt.Errorf("%w: projects is an inline table", ErrCodexConfigUnsafe)
		case len(full) >= 2 && full[0] == "projects" && full[1] == dir && !slices.Equal(table, own):
			return "", fmt.Errorf("%w: the project is named outside its own table", ErrCodexConfigUnsafe)
		case slices.Equal(table, own) && slices.Equal(keys, []string{"trust_level"}):
			if trust >= 0 {
				return "", fmt.Errorf("%w: trust_level is set twice", ErrCodexConfigUnsafe)
			}
			if strings.HasPrefix(value, `"""`) || strings.HasPrefix(value, "'''") {
				return "", fmt.Errorf("%w: trust_level is a multi-line string", ErrCodexConfigUnsafe)
			}
			trust, trustValue = i, value
		}
	}
	switch {
	case header < 0 && mentionsDir(config, dir):
		return "", fmt.Errorf("%w: the project is named somewhere other than a table hopper can read", ErrCodexConfigUnsafe)
	case header < 0:
		if config != "" && !strings.HasSuffix(config, "\n") {
			config += "\n"
		}
		if config != "" {
			config += "\n"
		}
		return config + "[projects." + tomlBasicString(dir) + "]\ntrust_level = \"trusted\"\n", nil
	case trustValue == `"trusted"` || trustValue == `'trusted'`:
		return config, nil
	case trust >= 0:
		indent := lines[trust][:len(lines[trust])-len(strings.TrimLeft(lines[trust], " \t"))]
		lines[trust] = indent + "trust_level = \"trusted\"\n"
	default:
		lines[header] = strings.TrimRight(lines[header], "\n") + "\ntrust_level = \"trusted\"\n"
	}
	return strings.Join(lines, ""), nil
}

// bracketDepth is how many arrays or inline tables s opens and leaves open,
// outside strings, so the lines of a multi-line array are not read as keys or
// headers.
func bracketDepth(s string) int {
	depth := 0
	var quote byte
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case quote == '"' && c == '\\':
			i++
		case c == quote:
			quote = 0
		case quote == 0 && (c == '[' || c == '{'):
			depth++
		case quote == 0 && (c == ']' || c == '}'):
			depth--
		}
	}
	return depth
}

// parseHeader reads a [table] or [[array]] header, comment already removed.
func parseHeader(text string) (keys []string, array, ok bool) {
	open, closing := "[", "]"
	if strings.HasPrefix(text, "[[") {
		open, closing, array = "[[", "]]", true
	}
	keys, rest, ok := parseKey(text[len(open):])
	if !ok || strings.TrimSpace(rest) != closing {
		return nil, false, false
	}
	return keys, array, true
}

// parseKey reads a TOML dotted key at the start of s and returns its parts
// and what follows, with leading whitespace removed.
func parseKey(s string) (keys []string, rest string, ok bool) {
	for {
		s = strings.TrimLeft(s, " \t")
		var key string
		switch {
		case strings.HasPrefix(s, `"`):
			key, s, ok = parseBasicString(s)
		case strings.HasPrefix(s, "'"):
			i := strings.IndexByte(s[1:], '\'')
			ok = i >= 0
			if ok {
				key, s = s[1:1+i], s[2+i:]
			}
		default:
			i := strings.IndexFunc(s, func(r rune) bool {
				return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-')
			})
			if i < 0 {
				i = len(s)
			}
			key, s, ok = s[:i], s[i:], i > 0
		}
		if !ok {
			return nil, "", false
		}
		keys = append(keys, key)
		s = strings.TrimLeft(s, " \t")
		if !strings.HasPrefix(s, ".") {
			return keys, s, true
		}
		s = s[1:]
	}
}

// parseBasicString reads a "..." string at the start of s, with its escapes.
func parseBasicString(s string) (value, rest string, ok bool) {
	var b strings.Builder
	for i := 1; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			return b.String(), s[i+1:], true
		case c == '\\':
			if i+1 >= len(s) {
				return "", "", false
			}
			i++
			switch e := s[i]; e {
			case 'b':
				b.WriteByte('\b')
			case 't':
				b.WriteByte('\t')
			case 'n':
				b.WriteByte('\n')
			case 'f':
				b.WriteByte('\f')
			case 'r':
				b.WriteByte('\r')
			case '"', '\\':
				b.WriteByte(e)
			case 'u', 'U':
				n := 4
				if e == 'U' {
					n = 8
				}
				if i+n >= len(s) {
					return "", "", false
				}
				r, err := strconv.ParseUint(s[i+1:i+1+n], 16, 32)
				if err != nil {
					return "", "", false
				}
				b.WriteRune(rune(r))
				i += n
			default:
				return "", "", false
			}
		case c == '\n':
			return "", "", false
		default:
			b.WriteByte(c)
		}
	}
	return "", "", false
}

type tomlLine struct {
	text string
	// code is false for a line inside a multi-line string.
	code bool
}

// tomlLines marks the lines that start inside a multi-line string, so text
// there is never taken for a table header. Each line is scanned in order, so
// delimiters inside comments and single-line strings don't open or close one.
func tomlLines(lines []string) []tomlLine {
	out := make([]tomlLine, len(lines))
	open := ""
	for i, l := range lines {
		out[i] = tomlLine{text: l, code: open == ""}
		for j := 0; j < len(l); {
			if open != "" {
				switch {
				case open == `"""` && l[j] == '\\':
					j += 2
				case strings.HasPrefix(l[j:], open):
					j += 3
					for k := 0; k < 2 && j < len(l) && l[j] == open[0]; k++ {
						j++
					}
					open = ""
				default:
					j++
				}
				continue
			}
			switch c := l[j]; {
			case c == '#':
				j = len(l)
			case strings.HasPrefix(l[j:], `"""`) || strings.HasPrefix(l[j:], `'''`):
				open = l[j : j+3]
				j += 3
			case c == '"':
				j++
				for j < len(l) && l[j] != '"' && l[j] != '\n' {
					if l[j] == '\\' {
						j++
					}
					j++
				}
				j++
			case c == '\'':
				j++
				if k := strings.IndexByte(l[j:], '\''); k >= 0 {
					j += k + 1
				} else {
					j = len(l)
				}
			default:
				j++
			}
		}
	}
	return out
}

// mentionsDir reports whether config names dir as a whole path anywhere: raw,
// or once TOML escapes are undone. Trust appends a table only when it can't
// be naming one the scanner missed.
func mentionsDir(config, dir string) bool {
	for _, text := range []string{config, unescapeLoosely(config)} {
		for from := 0; ; {
			i := strings.Index(text[from:], dir)
			if i < 0 {
				break
			}
			i += from
			if (i == 0 || !pathByte(text[i-1], true)) && (i+len(dir) == len(text) || !pathByte(text[i+len(dir)], false)) {
				return true
			}
			from = i + 1
		}
	}
	return false
}

// pathByte reports whether b would continue a path name, so a match next to it
// is part of a longer, different path. Before the dir a slash does too.
func pathByte(b byte, before bool) bool {
	return b >= 0x80 || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' ||
		b == '.' || b == '_' || b == '-' || before && b == '/'
}

// unescapeLoosely undoes TOML basic-string escapes wherever they appear.
func unescapeLoosely(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			continue
		}
		switch e := s[i+1]; e {
		case 'u', 'U':
			n := 4
			if e == 'U' {
				n = 8
			}
			if i+2+n <= len(s) {
				if r, err := strconv.ParseUint(s[i+2:i+2+n], 16, 32); err == nil {
					b.WriteRune(rune(r))
					i += 1 + n
					continue
				}
			}
			b.WriteByte(s[i])
		case '"', '\\':
			b.WriteByte(e)
			i++
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

// stripComment drops a # comment that is not inside a string.
func stripComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote == 0 && c == '#':
			return line[:i]
		case quote == 0 && (c == '"' || c == '\''):
			quote = c
		case quote == '"' && c == '\\':
			i++
		case c == quote:
			quote = 0
		}
	}
	return line
}

// tomlBasicString quotes s as a TOML basic string.
func tomlBasicString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '"' || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\u%04X`, r)
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}
