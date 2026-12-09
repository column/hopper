package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
)

func (h *harness) appendEvents(n int) {
	h.t.Helper()
	for range n {
		if _, err := h.store.AppendEvent(context.Background(), store.Event{Type: "test.event"}); err != nil {
			h.t.Fatalf("append event: %v", err)
		}
	}
}

func TestEventStreamReplaysThenFollows(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	h.task("existing")
	last, err := h.store.LastEventSeq(context.Background())
	if err != nil {
		t.Fatalf("last seq: %v", err)
	}

	s := h.openStream("?after=0", nil)
	for seq := int64(1); seq <= last; seq++ {
		if e := s.nextEvent(time.Second); e.Seq != seq {
			t.Fatalf("replayed seq %d, want %d", e.Seq, seq)
		}
	}
	s.expectQuiet(50 * time.Millisecond)

	task, _ := h.task("new")
	e := s.nextEvent(time.Second)
	if e.Seq != last+1 || e.Type != store.EventTaskCreated || e.TaskID != task.ID {
		t.Errorf("live event = %+v, want task.created for %s at seq %d", e, task.ID, last+1)
	}
}

func TestReconnectingWithTheLastSeqGivesNoGapAndNoDuplicate(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	h.srv.heartbeat = 5 * time.Millisecond
	h.appendEvents(7)
	var seen []int64
	read := func(s *stream, n int) {
		t.Helper()
		for range n {
			seen = append(seen, s.nextEvent(time.Second).Seq)
		}
	}

	first := h.openStream("?after=0", nil)
	read(first, 4)
	h.appendEvents(5)
	read(first, 3)
	first.close()

	h.appendEvents(10)
	second := h.openStream("?after="+itoa(seen[len(seen)-1]), nil)
	read(second, 5)
	second.close()

	h.appendEvents(2)
	last, err := h.store.LastEventSeq(context.Background())
	if err != nil {
		t.Fatalf("last seq: %v", err)
	}
	third := h.openStream("?after=0", http.Header{"Last-Event-ID": {itoa(seen[len(seen)-1])}})
	read(third, int(last)-len(seen))
	third.expectQuiet(50 * time.Millisecond)

	for i, seq := range seen {
		if want := int64(i + 1); seq != want {
			t.Fatalf("events seen = %v; position %d has seq %d, want %d", seen, i, seq, want)
		}
	}
	if int64(len(seen)) != last {
		t.Errorf("saw %d events, want all %d", len(seen), last)
	}
}

func TestEventStreamSendsHeartbeats(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	h.srv.heartbeat = 10 * time.Millisecond
	s := h.openStream("", nil)
	deadline := time.After(time.Second)
	for {
		select {
		case f := <-s.frames:
			if f.comment == "heartbeat" {
				return
			}
		case <-deadline:
			t.Fatal("no heartbeat within a second")
		}
	}
}

func TestEventStreamRefusesABadStart(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	for _, after := range []string{"abc", "-1"} {
		decodeResponse(t, h.do(http.MethodGet, "/v1/events?after="+after, h.token, ""), http.StatusBadRequest, nil)
	}
}

func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}

func TestEventStreamMissesNothingWrittenWhileItConnects(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	const writes = 300
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range writes {
			if _, err := h.store.AppendEvent(context.Background(), store.Event{Type: "test.event"}); err != nil {
				t.Errorf("append event: %v", err)
				return
			}
		}
	}()
	s := h.openStream("?after=0", nil)
	<-done
	for want := int64(1); want <= writes+1; want++ {
		if e := s.nextEvent(2 * time.Second); e.Seq != want {
			t.Fatalf("got seq %d, want %d", e.Seq, want)
		}
	}
	s.expectQuiet(50 * time.Millisecond)
}

func TestPairingAgainEndsOpenStreams(t *testing.T) {
	h := newHarness(t, Config{Dev: true})
	s := h.openStream("?after=0", nil)
	paired := s.nextEvent(time.Second)

	if _, err := h.store.CreatePairing(context.Background()); err != nil {
		t.Fatalf("pair again: %v", err)
	}
	h.appendEvents(1)
	deadline := time.After(time.Second)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				return
			}
			if f.data != "" {
				t.Fatalf("a stream on the revoked token got %s after seq %d", f.data, paired.Seq)
			}
		case <-deadline:
			t.Fatal("the stream stayed open after its token was revoked")
		}
	}
}

func TestPairingAgainEndsAStreamMidReplay(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t, Config{Dev: true})
	// Big payloads keep the server blocked on writes, several batches behind.
	payload := json.RawMessage(`{"pad":"` + strings.Repeat("x", 8<<10) + `"}`)
	for range 3 * replayBatch {
		if _, err := h.store.AppendEvent(ctx, store.Event{Type: "test.event", Payload: payload}); err != nil {
			t.Fatalf("append event: %v", err)
		}
	}
	s := h.openStream("?after=0", nil)
	s.nextEvent(time.Second)
	lastBefore, err := h.store.LastEventSeq(ctx)
	if err != nil {
		t.Fatalf("last seq: %v", err)
	}
	if _, err := h.store.CreatePairing(ctx); err != nil {
		t.Fatalf("pair again: %v", err)
	}
	h.appendEvents(1)

	deadline := time.After(5 * time.Second)
	for {
		select {
		case f, ok := <-s.frames:
			if !ok {
				return
			}
			if f.data == "" {
				continue
			}
			if seq, _ := strconv.ParseInt(f.id, 10, 64); seq > lastBefore {
				t.Fatalf("a stream on the revoked token got seq %d, written after the rotation at %d", seq, lastBefore)
			}
		case <-deadline:
			t.Fatal("the stream stayed open after its token was revoked")
		}
	}
}
