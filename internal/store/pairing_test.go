package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
)

func TestPairingTokenIsHashedAndANewOneRevokesTheOld(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })

	if ok, err := s.PairingTokenMatches(ctx, ""); err != nil || ok {
		t.Fatalf("before pairing: matches=%t err=%v, want no match", ok, err)
	}
	first, err := s.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("create pairing: %v", err)
	}
	if ok, err := s.PairingTokenMatches(ctx, first.Token); err != nil || !ok {
		t.Fatalf("first token: matches=%t err=%v, want a match", ok, err)
	}
	var stored string
	if err := s.db.QueryRowContext(ctx, "SELECT token_hash FROM pairing").Scan(&stored); err != nil {
		t.Fatalf("read stored hash: %v", err)
	}
	if strings.Contains(stored, first.Token) {
		t.Errorf("the token itself is stored")
	}

	second, err := s.CreatePairing(ctx)
	if err != nil {
		t.Fatalf("create second pairing: %v", err)
	}
	if ok, _ := s.PairingTokenMatches(ctx, first.Token); ok {
		t.Errorf("the first token still matches after pairing again")
	}
	if ok, _ := s.PairingTokenMatches(ctx, second.Token); !ok {
		t.Errorf("the second token does not match")
	}

	events, err := s.EventsAfter(ctx, 0, 10)
	if err != nil {
		t.Fatalf("events: %v", err)
	}
	if len(events) != 2 || events[0].Type != EventPairingCreated {
		t.Fatalf("events = %+v, want two pairing.created", events)
	}
	for _, e := range events {
		if strings.Contains(string(e.Payload), first.Token) || strings.Contains(string(e.Payload), second.Token) {
			t.Errorf("event %d carries a token: %s", e.Seq, e.Payload)
		}
	}
}

func TestPairingTokensNeverStartWithADash(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t, filepath.Join(t.TempDir(), "hopper.db"))
	t.Cleanup(func() { closeTestStore(t, s) })

	for range 2000 {
		p, err := s.CreatePairing(ctx)
		if err != nil {
			t.Fatalf("create pairing: %v", err)
		}
		if strings.HasPrefix(p.Token, "-") {
			t.Fatalf("token %q starts with a dash, so `hopper up --pair <url> <token>` reads it as a flag", p.Token)
		}
	}
}
