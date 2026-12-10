package main

import (
	"context"
	"log/slog"
	"slices"
	"time"

	"github.com/column/hopper/internal/approve"
	"github.com/column/hopper/internal/site"
	"github.com/column/hopper/internal/workflow"
)

const (
	askRetry      = 30 * time.Second
	askFinalLimit = 5 * time.Second
)

// askReporter tells the daemon what the laptop's runs wait on Ben for, so
// their tasks show as needing him until he has done it.
type askReporter struct {
	asks   func(ctx context.Context) ([]workflow.Ask, error)
	send   func(ctx context.Context, asks []workflow.Ask) error
	wake   chan struct{}
	sent   []workflow.Ask
	synced bool
}

func newAskReporter(
	runs *approve.Service,
	bastion *site.Bastion,
	send func(ctx context.Context, asks []workflow.Ask) error,
) *askReporter {
	return &askReporter{
		asks: func(ctx context.Context) ([]workflow.Ask, error) { return runs.Asks(ctx, bastion.Status()) },
		send: send,
		wake: make(chan struct{}, 1),
	}
}

// Wake is safe before the reporter exists, as hopper up starts.
func (a *askReporter) Wake() {
	if a == nil {
		return
	}
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// Run reports the asks whenever they change, and clears them as hopper up
// stops, since nothing then answers them here.
func (a *askReporter) Run(ctx context.Context) error {
	retry := time.NewTimer(0)
	defer retry.Stop()
	for {
		select {
		case <-ctx.Done():
			a.clear(ctx)
			return nil
		case <-a.wake:
		case <-retry.C:
		}
		if err := a.report(ctx); err != nil && ctx.Err() == nil {
			slog.Warn("report what runs wait on Ben for", "err", err)
			retry.Reset(askRetry)
		}
	}
}

func (a *askReporter) report(ctx context.Context) error {
	asks, err := a.asks(ctx)
	if err != nil {
		return err
	}
	if a.synced && slices.Equal(asks, a.sent) {
		return nil
	}
	if err := a.send(ctx, asks); err != nil {
		return err
	}
	a.sent, a.synced = asks, true
	return nil
}

func (a *askReporter) clear(ctx context.Context) {
	if a.synced && len(a.sent) == 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), askFinalLimit)
	defer cancel()
	if err := a.send(ctx, nil); err != nil {
		slog.Warn("clear what runs wait on Ben for", "err", err)
	}
}
