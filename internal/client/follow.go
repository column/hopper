package client

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/column/hopper/internal/store"
)

const (
	minBackoff = 250 * time.Millisecond
	maxBackoff = 10 * time.Second
)

// Link is whether the client is following the daemon's event stream.
type Link struct {
	Connected bool   `json:"connected"`
	Error     string `json:"error,omitempty"`
}

// Follower applies the daemon's events in order, from the stored cursor, and
// reconnects with backoff. Each event's sequence number is stored once it is
// applied, so a restart neither skips nor repeats one.
type Follower struct {
	stream  string
	cursors *Cursors
	apply   func(context.Context, store.Event) error
	link    func(Link)

	events  func(ctx context.Context, after int64, opened func(), apply func(store.Event) error) error
	lastSeq func(context.Context) (int64, error)
	sleep   func(context.Context, time.Duration) error
}

func NewFollower(
	d *Daemon,
	cursors *Cursors,
	apply func(context.Context, store.Event) error,
	link func(Link),
) *Follower {
	return &Follower{
		stream:  d.URL(),
		cursors: cursors,
		apply:   apply,
		link:    link,
		events:  d.Events,
		lastSeq: d.LastSeq,
		sleep:   sleepCtx,
	}
}

func (f *Follower) Run(ctx context.Context) error {
	backoff := minBackoff
	for {
		err := f.follow(ctx, func() { backoff = minBackoff })
		if ctx.Err() != nil {
			return nil
		}
		slog.Warn("daemon event stream dropped", "daemon", f.stream, "retry_in", backoff, "err", err)
		f.link(Link{Error: err.Error()})
		if err := f.sleep(ctx, backoff); err != nil {
			return nil
		}
		backoff = min(backoff*2, maxBackoff)
	}
}

func (f *Follower) follow(ctx context.Context, connected func()) error {
	after, err := f.start(ctx)
	if err != nil {
		return err
	}
	opened := func() {
		slog.Info("following daemon events", "daemon", f.stream, "after", after)
		connected()
		f.link(Link{Connected: true})
	}
	return f.events(ctx, after, opened, func(e store.Event) error {
		if err := f.apply(ctx, e); err != nil {
			return fmt.Errorf("apply event %d (%s): %w", e.Seq, e.Type, err)
		}
		slog.Debug("applied daemon event", "seq", e.Seq, "type", e.Type, "task", e.TaskID)
		return f.cursors.Set(ctx, f.stream, e.Seq)
	})
}

// start is the stored cursor, or 0 when the daemon has fewer events than the
// cursor says were read: its database was replaced, and every event is new.
func (f *Follower) start(ctx context.Context) (int64, error) {
	after, err := f.cursors.Get(ctx, f.stream)
	if err != nil {
		return 0, err
	}
	last, err := f.lastSeq(ctx)
	if err != nil {
		return 0, err
	}
	if last >= after {
		return after, nil
	}
	slog.Warn("the daemon has fewer events than this laptop has read; reading them all again", "daemon", f.stream, "cursor", after, "daemon_last", last)
	if err := f.cursors.Set(ctx, f.stream, 0); err != nil {
		return 0, err
	}
	return 0, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
