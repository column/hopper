package workflow

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"slices"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/validate"
)

const (
	askReasonLimit = 200
	askKeyLimit    = 100
	maxAsks        = 50
)

// Ask is something hopper up reports Ben must do at the laptop for a task's
// run, such as start the bastion or enter its PIN.
type Ask struct {
	TaskID string `json:"task_id"`
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

func (a Ask) validate() error {
	if a.TaskID == "" || a.Key == "" {
		return validate.Errorf("an ask needs task_id and key")
	}
	if len(a.Key) > askKeyLimit {
		return validate.Errorf("key is %d bytes; the limit is %d", len(a.Key), askKeyLimit)
	}
	return validate.Text("reason", a.Reason, askReasonLimit)
}

// SetAsks replaces every ask hopper up reported before with asks, so a task
// needs Ben while one of its own is open. A task that no longer exists is
// passed over.
func (s *Service) SetAsks(ctx context.Context, asks []Ask) error {
	if len(asks) > maxAsks {
		return validate.Errorf("%d asks; the limit is %d", len(asks), maxAsks)
	}
	want := map[string][]store.Wait{}
	for _, a := range asks {
		if err := a.validate(); err != nil {
			return err
		}
		want[a.TaskID] = append(want[a.TaskID], store.Wait{Key: a.Key, Reason: a.Reason})
	}
	held, err := s.store.ListWaits(ctx, store.WaitFilter{Kind: store.WaitBen})
	if err != nil {
		return err
	}
	for _, w := range held {
		if _, ok := want[w.TaskID]; !ok {
			want[w.TaskID] = nil
		}
	}
	for _, taskID := range slices.Sorted(maps.Keys(want)) {
		_, err := s.store.UpdateWaits(ctx, taskID, map[store.WaitKind][]store.Wait{store.WaitBen: want[taskID]})
		if errors.Is(err, store.ErrNotFound) {
			slog.Debug("an ask for a task that is gone", "task", taskID)
			continue
		}
		if err != nil {
			return err
		}
	}
	return nil
}
