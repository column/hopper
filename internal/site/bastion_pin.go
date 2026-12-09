package site

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	askpassSocket   = "askpass.sock"
	promptLimit     = 1024
	pinLimit        = 128
	promptReadLimit = 10 * time.Second
	pinWriteLimit   = 5 * time.Second
)

// ErrNoPINPrompt is a PIN sent when ssh is not asking for one.
var ErrNoPINPrompt = fmt.Errorf("%w: nothing is asking for a PIN", ErrBastionBusy)

// pinPrompt is ssh asking, through hopper's askpass, for the YubiKey PIN.
// Ben answers in the page, which has the keyboard; a dialog from a
// background process does not get it.
type pinPrompt struct {
	text  string
	reply chan string
}

// listenAskpass takes ssh's PIN prompts, from `hopper up askpass`, on a
// socket in the bastion directory, which only Ben can reach, for as long as
// a connection is being opened.
func (b *Bastion) listenAskpass() (string, func(), error) {
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		return "", nil, fmt.Errorf("create %s: %w", b.dir, err)
	}
	path := filepath.Join(b.dir, askpassSocket)
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", nil, fmt.Errorf("remove the old askpass socket: %w", err)
	}
	ln, err := net.Listen("unix", path)
	if err != nil {
		return "", nil, fmt.Errorf("listen for askpass: %w", err)
	}
	done := make(chan struct{})
	var serving sync.WaitGroup
	serving.Go(func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			serving.Go(func() { b.servePIN(conn, done) })
		}
	})
	stop := func() {
		close(done)
		if err := ln.Close(); err != nil {
			slog.Debug("close the askpass socket", "err", err)
		}
		serving.Wait()
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			slog.Debug("remove the askpass socket", "err", err)
		}
	}
	return path, stop, nil
}

// servePIN reads one prompt line and answers it with the PIN Ben enters, or
// closes with no answer if he cancels or the connection attempt ends.
func (b *Bastion) servePIN(conn net.Conn, done <-chan struct{}) {
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(promptReadLimit)); err != nil {
		return
	}
	line, err := bufio.NewReader(io.LimitReader(conn, promptLimit)).ReadString('\n')
	if err != nil {
		slog.Warn("read the askpass prompt", "err", err)
		return
	}
	p := &pinPrompt{text: cleanTerminalLine(line), reply: make(chan string, 1)}
	b.mu.Lock()
	b.pin = p
	b.mu.Unlock()
	b.notify()
	slog.Info("ssh asks for the YubiKey PIN", "prompt", p.text)
	defer func() {
		b.mu.Lock()
		if b.pin == p {
			b.pin = nil
		}
		b.mu.Unlock()
		b.notify()
	}()
	select {
	case pin := <-p.reply:
		if pin == "" {
			return
		}
		if err := conn.SetWriteDeadline(time.Now().Add(pinWriteLimit)); err != nil {
			return
		}
		if _, err := io.WriteString(conn, pin+"\n"); err != nil {
			slog.Warn("hand the PIN to askpass", "err", err)
		}
	case <-done:
	}
}

// EnterPIN answers ssh's PIN prompt. An empty PIN cancels it.
func (b *Bastion) EnterPIN(pin string) error {
	if len(pin) > pinLimit || strings.ContainsAny(pin, "\r\n") {
		return fmt.Errorf("%w: that is not a PIN", ErrBastionBusy)
	}
	b.mu.Lock()
	p := b.pin
	b.pin = nil
	b.mu.Unlock()
	if p == nil {
		return ErrNoPINPrompt
	}
	p.reply <- pin
	b.notify()
	return nil
}
