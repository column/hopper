package run

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// A saved plan holds the root's prior state and any sensitive values in
// cleartext, which the devbox must never read. The laptop seals each plan
// file with a key only it holds before the devbox keeps it, and opens it
// again to send it to the bastion with an apply.

const (
	planKeyBytes = 32
	sealOverhead = 12 + 16 + sha256.Size // GCM nonce and tag, and the output digest
	// MaxSealedPlanBytes is the largest sealed plan file the devbox keeps.
	MaxSealedPlanBytes = MaxPlanBytes + sealOverhead
)

// PlanSealer seals and opens plan files with the laptop's key.
type PlanSealer struct {
	aead cipher.AEAD
}

// LoadPlanSealer reads the laptop's plan key from path, making one the
// first time.
func LoadPlanSealer(path string) (*PlanSealer, error) {
	key, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		key, err = makePlanKey(path)
	}
	if err != nil {
		return nil, fmt.Errorf("read the plan key: %w", err)
	}
	return NewPlanSealer(key)
}

// NewPlanSealer seals with a 32-byte key.
func NewPlanSealer(key []byte) (*PlanSealer, error) {
	if len(key) != planKeyBytes {
		return nil, fmt.Errorf("the plan key is %d bytes, not %d", len(key), planKeyBytes)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("make the plan cipher: %w", err)
	}
	aead, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("make the plan cipher: %w", err)
	}
	return &PlanSealer{aead: aead}, nil
}

func makePlanKey(path string) ([]byte, error) {
	key := make([]byte, planKeyBytes)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("make a plan key: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("make %s: %w", filepath.Dir(path), err)
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if errors.Is(err, fs.ErrExist) {
		return os.ReadFile(path)
	}
	if err != nil {
		return nil, fmt.Errorf("create %s: %w", path, err)
	}
	if _, err := f.Write(key); err != nil {
		f.Close()
		return nil, fmt.Errorf("write %s: %w", path, err)
	}
	if err := f.Close(); err != nil {
		return nil, fmt.Errorf("close %s: %w", path, err)
	}
	return key, nil
}

// SealedPlan is what a sealed plan file holds: the plan file, and the
// sha256 of the output the plan step sent the devbox, so a card can check
// that what it shows Ben is what that plan printed.
type SealedPlan struct {
	Plan         []byte
	OutputSHA256 [sha256.Size]byte
}

// Seal encrypts the plan file of a plan step and the digest of its output,
// bound to that step, so the devbox cannot read the plan, change the output
// Ben reads, or pass off another step's plan as this one.
func (p *PlanSealer) Seal(
	requestID string,
	step int,
	plan, output []byte,
) ([]byte, error) {
	nonce := make([]byte, p.aead.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("make a nonce: %w", err)
	}
	sum := sha256.Sum256(output)
	payload := append(sum[:], plan...)
	return p.aead.Seal(nonce, nonce, payload, planAAD(requestID, step)), nil
}

// Open decrypts a plan file Seal made for the same step.
func (p *PlanSealer) Open(
	requestID string,
	step int,
	sealed []byte,
) (SealedPlan, error) {
	n := p.aead.NonceSize()
	if len(sealed) < n {
		return SealedPlan{}, errors.New("the sealed plan file is too short")
	}
	payload, err := p.aead.Open(nil, sealed[:n], sealed[n:], planAAD(requestID, step))
	if err != nil {
		return SealedPlan{}, fmt.Errorf("open the plan file of %s step %d: it was not sealed by this laptop for that step: %w", requestID, step, err)
	}
	if len(payload) < sha256.Size {
		return SealedPlan{}, errors.New("the sealed plan file holds no output digest")
	}
	var sp SealedPlan
	copy(sp.OutputSHA256[:], payload)
	sp.Plan = payload[sha256.Size:]
	return sp, nil
}

// CheckOutput is whether output is what the plan step sent the devbox.
func (sp SealedPlan) CheckOutput(output []byte) error {
	if sha256.Sum256(output) != sp.OutputSHA256 {
		return errors.New("the devbox's output of the plan is not what the plan printed")
	}
	return nil
}

func planAAD(requestID string, step int) []byte {
	return fmt.Appendf(nil, "hopper plan %s step %d", requestID, step)
}
