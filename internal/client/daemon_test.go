package client

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/column/hopper/internal/api"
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
		"terminal": func() error {
			_, err := d.DialTerm(ctx, "/v1/term/s-1")
			return err
		},
		"box port": func() error {
			_, err := d.DialBoxPort(ctx, "t-1", 3000)
			return err
		},
		"linked box ports": func() error {
			_, err := d.LinkedBoxPorts(ctx, "t-1")
			return err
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
				if name != "snapshot" && name != "linked box ports" && !strings.Contains(err.Error(), "no answer from the daemon") {
					t.Errorf("err = %v, want the connect timeout", err)
				}
			case <-time.After(2 * time.Second):
				t.Fatal("still waiting on a daemon that never answers")
			}
		})
	}
}

func TestDialTermCarriesTheDaemonsRefusal(t *testing.T) {
	d := newDaemon(t)
	_, err := NewDaemon(d.cfg).DialTerm(context.Background(), "/v1/term/s-missing")
	var refused *RefusedError
	if !errors.As(err, &refused) || refused.Status != http.StatusNotFound {
		t.Fatalf("err = %v, want a 404 refusal", err)
	}
	var apiErr *api.Error
	if !errors.As(err, &apiErr) || apiErr.Code != api.CodeNotFound {
		t.Errorf("err = %v, want the daemon's not_found error", err)
	}
}

func TestLinkedBoxPortsAreAnOpenTasksLocalhostLinksAndCrit(t *testing.T) {
	details := map[string]string{
		"/v1/tasks/t-open":   `{"task":{"stage":"coding"},"links":[{"url":"https://github.com/x/pull/1"},{"box_port":3000},{"box_port":5173}],"crit_port":41000}`,
		"/v1/tasks/t-closed": `{"task":{"stage":"closed","closed_at":"2026-12-09T00:00:00Z"},"links":[{"box_port":3000}]}`,
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, ok := details[r.URL.Path]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"code":"not_found","message":"no task"}`))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	d := NewDaemon(Config{URL: srv.URL, Token: "tok"})
	ctx := context.Background()
	for id, want := range map[string][]int{"t-open": {3000, 5173, 41000}, "t-closed": nil, "t-gone": nil} {
		got, err := d.LinkedBoxPorts(ctx, id)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: %v, %v; want %v", id, got, err, want)
		}
	}
}
