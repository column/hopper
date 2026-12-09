package runlog

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/column/hopper/internal/store"
)

func TestDecisionAndBytesRoundTrip(t *testing.T) {
	ctx := context.Background()
	l := openLog(t)
	err := l.Create(ctx, Entry{
		RunID: "run-1", RequestID: "r-1", TaskID: "t-1", Step: 1, Site: "laptop", Argv: []string{"true"},
		Target: json.RawMessage(`{}`), Digest: "d", State: store.RunApproved, Decision: "approved",
	})
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if e, err := l.Get(ctx, "run-1"); err != nil || e.Decision != "approved" || e.Bytes != 0 {
		t.Fatalf("created entry = %+v, %v", e, err)
	}
	if _, err := l.Update(ctx, "run-1", func(e *Entry) {
		e.State = store.RunSucceeded
		e.Bytes = 1 << 33
	}); err != nil {
		t.Fatalf("update: %v", err)
	}
	if e, err := l.Get(ctx, "run-1"); err != nil || e.Decision != "approved" || e.Bytes != 1<<33 {
		t.Errorf("updated entry = %+v, %v", e, err)
	}
}
