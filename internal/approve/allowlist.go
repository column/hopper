package approve

import (
	"context"
	"log/slog"

	"github.com/column/hopper/internal/pci"
	"github.com/column/hopper/internal/run"
	"github.com/column/hopper/internal/runlog"
)

// allowlist starts a pci run with no card when Ben has turned the allowlist
// on and every step is on the allow table. Anything else, or a run that
// cannot run here as it stands, gets an ordinary card. Its decisions carry
// the digest of the run as classified, so it runs exactly that. s.mu is
// held.
func (s *Service) allowlist(ctx context.Context, id string) error {
	v := s.held[id]
	if !s.pciAllowlist || s.base == nil || s.quiesced || v.Run.Site != run.SitePCI || !allAllowed(v.Run) {
		return nil
	}
	st, err := s.status(ctx, v)
	if err != nil {
		return err
	}
	if st.Problem != "" || st.Next != 1 {
		return nil
	}
	var (
		decisions []approval
		entries   []runlog.Entry
	)
	for step := 1; step <= len(st.Steps); step++ {
		d := s.decision(v, st, step, Allowlisted, "")
		decisions = append(decisions, d)
		entries = append(entries, decisionEntry(v, st, d))
	}
	if err := s.record(ctx, decisions, entries, nil); err != nil {
		return err
	}
	slog.Info("pci run allowlisted", "request", id, "steps", len(st.Steps), "digest", st.Digest)
	s.changed()
	if err := s.refreshPinned(ctx, id); err != nil {
		return err
	}
	s.start(id)
	return nil
}

// allAllowed reports whether every step of a pci run is on the allow table.
func allAllowed(r run.Request) bool {
	commands, err := r.Compose()
	if err != nil {
		return false
	}
	for i, step := range r.Steps {
		if step.Classify(commands[i]).Class != pci.Allow {
			return false
		}
	}
	return true
}
