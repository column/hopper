package main

import (
	"net"
	"testing"

	"github.com/column/hopper/internal/client"
)

func TestListenPageKeepsItsPortAndKey(t *testing.T) {
	home := t.TempDir()
	port := func(ln net.Listener) int { return ln.Addr().(*net.TCPAddr).Port }

	ln, first, err := listenPage(home, "")
	if err != nil {
		t.Fatalf("first listen: %v", err)
	}
	if first.Port != port(ln) || len(first.Key) < 32 {
		t.Errorf("first page = %+v on port %d", first, port(ln))
	}
	ln.Close()

	ln, again, err := listenPage(home, "")
	if err != nil {
		t.Fatalf("listen again: %v", err)
	}
	if again != first || port(ln) != first.Port {
		t.Errorf("after a restart the page is %+v on port %d, want %+v", again, port(ln), first)
	}

	// The old listener still holds the port, as another program would.
	moved, fallback, err := listenPage(home, "")
	if err != nil {
		t.Fatalf("listen with the port taken: %v", err)
	}
	defer moved.Close()
	ln.Close()
	if fallback.Port == first.Port || fallback.Port != port(moved) || fallback.Key != first.Key {
		t.Errorf("with the port taken the page is %+v, want another port and the same key", fallback)
	}
	if saved, err := client.LoadPage(home); err != nil || saved != fallback {
		t.Errorf("saved page = %+v, %v; want %+v", saved, err, fallback)
	}

	if _, _, err := listenPage(home, "0.0.0.0:0"); err == nil {
		t.Error("listening off loopback was allowed")
	}
}

func TestThePrintedPairCommandTakesATokenThatStartsWithADash(t *testing.T) {
	t.Cleanup(func() { _ = upCmd.Flags().Set("pair", "false") })
	if err := upCmd.ParseFlags([]string{"--pair", "http://127.0.0.1:7467", "--", "-t3HKSMRo"}); err != nil {
		t.Fatalf("parse: %v", err)
	}
	args := upCmd.Flags().Args()
	if err := upCmd.Args(upCmd, args); err != nil {
		t.Fatalf("args %q: %v", args, err)
	}
	if args[1] != "-t3HKSMRo" {
		t.Errorf("token is %q; want -t3HKSMRo", args[1])
	}
}
