package client

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/store"
)

func TestADaemonThatNeverAnswersTimesOut(t *testing.T) {
	release := make(chan struct{})
	stalled := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(stalled.Close)
	t.Cleanup(func() { close(release) })

	d := NewDaemon(Config{URL: stalled.URL, Token: "tok"})
	d.snapshotTimeout = 50 * time.Millisecond
	d.connectTimeout = 50 * time.Millisecond
	ctx := context.Background()

	tests := map[string]func() error{
		"snapshot": func() error {
			_, err := d.LastSeq(ctx)
			return err
		},
		"event stream": func() error {
			return d.Events(ctx, 0, func() { t.Error("stream reported open") }, func(store.Event) error { return nil })
		},
	}
	for name, call := range tests {
		t.Run(name, func(t *testing.T) {
			done := make(chan error, 1)
			go func() { done <- call() }()
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("no error from a daemon that never answered")
				}
				if name == "event stream" && !strings.Contains(err.Error(), "no answer from the daemon") {
					t.Errorf("err = %v, want the connect timeout", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("still waiting on a daemon that never answers")
			}
		})
	}
}
