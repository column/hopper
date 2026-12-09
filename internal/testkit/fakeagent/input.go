package fakeagent

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

const (
	pasteStart = "\x1b[200~"
	pasteEnd   = "\x1b[201~"
)

// input splits what is typed into the agent into submitted texts. A pasted
// block (between bracketed-paste markers) keeps its line breaks, so a
// multi-line message arrives as one prompt; Enter outside a paste submits.
type input struct {
	r *bufio.Reader
}

func newInput(r io.Reader) *input {
	return &input{r: bufio.NewReader(r)}
}

func (in *input) next() (string, error) {
	var (
		text    []byte
		pasting bool
	)
	for {
		b, err := in.r.ReadByte()
		if err != nil {
			if err == io.EOF && len(text) > 0 {
				return string(text), nil
			}
			return "", err
		}
		switch {
		case b == 0x1b:
			marker, err := in.r.Peek(len(pasteStart) - 1)
			switch {
			case err == nil && "\x1b"+string(marker) == pasteStart:
				pasting = true
				_, _ = in.r.Discard(len(marker))
			case err == nil && "\x1b"+string(marker) == pasteEnd:
				pasting = false
				_, _ = in.r.Discard(len(marker))
			default:
				text = append(text, b)
			}
		case b == '\r' || b == '\n':
			if !pasting {
				return string(text), nil
			}
			text = append(text, '\n')
		default:
			text = append(text, b)
		}
	}
}

// rawTerminal turns off line editing and echo when the agent runs in a
// terminal, so a long pasted line is not cut at the terminal's line limit and
// the pane shows only what the agent prints. Outside a terminal it does nothing.
func rawTerminal(f *os.File) error {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return nil
	}
	cmd := exec.Command("stty", "-icanon", "-echo", "min", "1", "time", "0")
	cmd.Stdin = f
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("stty: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}
