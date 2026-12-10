package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

const EventPairingCreated EventType = "pairing.created"

type Pairing struct {
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"created_at"`
}

// CreatePairing makes a new pairing token and revokes any earlier one. Only a
// hash is stored, so the returned token is the only copy. The token is hex so
// it never starts with a dash, which a command line would read as a flag.
func (s *Store) CreatePairing(ctx context.Context) (*Pairing, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate pairing token: %w", err)
	}
	p := Pairing{Token: hex.EncodeToString(secret), CreatedAt: storedTime(s.now())}
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		_, err := tx.ExecContext(ctx, `
INSERT INTO pairing (id, token_hash, created_at)
VALUES (1, ?, ?)
ON CONFLICT (id) DO UPDATE SET
    token_hash = excluded.token_hash,
    created_at = excluded.created_at`, hashToken(p.Token), formatTime(p.CreatedAt))
		if err != nil {
			return fmt.Errorf("save pairing: %w", err)
		}
		payload, err := json.Marshal(map[string]time.Time{"created_at": p.CreatedAt})
		if err != nil {
			return fmt.Errorf("encode pairing event: %w", err)
		}
		_, err = appendEvent(ctx, tx, p.CreatedAt, Event{Type: EventPairingCreated, Payload: payload})
		return err
	})
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// PairingTokenMatches reports whether token is the current pairing token.
// With no pairing yet, nothing matches.
func (s *Store) PairingTokenMatches(ctx context.Context, token string) (bool, error) {
	var stored string
	err := s.db.QueryRowContext(ctx, "SELECT token_hash FROM pairing WHERE id = 1").Scan(&stored)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("read pairing: %w", err)
	}
	return subtle.ConstantTimeCompare([]byte(hashToken(token)), []byte(stored)) == 1, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}
