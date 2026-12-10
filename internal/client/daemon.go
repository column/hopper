package client

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/coder/websocket"

	"github.com/column/hopper/internal/api"
	"github.com/column/hopper/internal/store"
)

const (
	maxReplyBytes   = 12 << 20
	snapshotTimeout = 15 * time.Second
	// A healthy stream lives as long as the client; only reaching the daemon
	// and getting its headers is bounded.
	streamConnectTimeout = 15 * time.Second
	// The daemon sends a heartbeat every 15 seconds; a stream silent for
	// longer than this is dead, as after the laptop sleeps.
	streamIdleTimeout = 45 * time.Second
)

// Daemon calls the daemon's HTTP API with the pairing token.
type Daemon struct {
	cfg             Config
	http            *http.Client
	snapshotTimeout time.Duration
	connectTimeout  time.Duration
}

func NewDaemon(cfg Config) *Daemon {
	return &Daemon{
		cfg:             cfg,
		http:            &http.Client{},
		snapshotTimeout: snapshotTimeout,
		connectTimeout:  streamConnectTimeout,
	}
}

func (d *Daemon) URL() string { return d.cfg.URL }

// Reply is a daemon response as it came: the page reads the daemon's own JSON
// and error codes.
type Reply struct {
	Status int
	Body   []byte
}

func (d *Daemon) Relay(
	ctx context.Context,
	method, path string,
	body []byte,
) (Reply, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	resp, err := d.do(ctx, method, path, reader)
	if err != nil {
		return Reply{}, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
	if err != nil {
		return Reply{}, fmt.Errorf("read %s %s from the daemon: %w", method, path, err)
	}
	return Reply{Status: resp.StatusCode, Body: data}, nil
}

// LastSeq is the newest event the daemon has, from its queue snapshot.
func (d *Daemon) LastSeq(ctx context.Context) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, d.snapshotTimeout)
	defer cancel()
	reply, err := d.Relay(ctx, http.MethodGet, "/v1/view", nil)
	if err != nil {
		return 0, err
	}
	if err := reply.err(); err != nil {
		return 0, fmt.Errorf("get /v1/view: %w", err)
	}
	var view struct {
		Seq int64 `json:"seq"`
	}
	if err := json.Unmarshal(reply.Body, &view); err != nil {
		return 0, fmt.Errorf("decode /v1/view: %w", err)
	}
	return view.Seq, nil
}

func (r Reply) err() error {
	if r.Status == http.StatusOK {
		return nil
	}
	var apiErr api.Error
	if err := json.Unmarshal(r.Body, &apiErr); err != nil || apiErr.Message == "" {
		return fmt.Errorf("daemon answered %d: %s", r.Status, strings.TrimSpace(string(r.Body)))
	}
	return &apiErr
}

// Events reads one event stream connection from after, calling opened once
// the daemon accepts it and apply for each event in order. It returns when
// the stream ends, apply fails or ctx is done.
func (d *Daemon) Events(
	ctx context.Context,
	after int64,
	opened func(),
	apply func(store.Event) error,
) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	connecting := time.AfterFunc(d.connectTimeout, func() {
		cancel(fmt.Errorf("no answer from the daemon within %s", d.connectTimeout))
	})
	resp, err := d.do(ctx, http.MethodGet, "/v1/events?after="+strconv.FormatInt(after, 10), nil)
	connecting.Stop()
	if err != nil {
		if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
			return fmt.Errorf("open event stream: %w", cause)
		}
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(io.LimitReader(resp.Body, maxReplyBytes))
		return fmt.Errorf("open event stream: %w", Reply{Status: resp.StatusCode, Body: data}.err())
	}
	opened()

	idle := time.AfterFunc(streamIdleTimeout, func() {
		cancel(fmt.Errorf("no event or heartbeat for %s", streamIdleTimeout))
	})
	defer idle.Stop()
	err = readEvents(resp.Body, func() { idle.Reset(streamIdleTimeout) }, apply)
	if cause := context.Cause(ctx); cause != nil && !errors.Is(cause, context.Canceled) {
		return fmt.Errorf("event stream: %w", cause)
	}
	return err
}

func readEvents(
	r io.Reader,
	alive func(),
	apply func(store.Event) error,
) error {
	lines := bufio.NewReader(r)
	var data strings.Builder
	for {
		line, err := lines.ReadString('\n')
		if err != nil {
			return fmt.Errorf("read event stream: %w", err)
		}
		alive()
		line = strings.TrimRight(line, "\r\n")
		switch {
		case line == "":
			if data.Len() == 0 {
				continue
			}
			var e store.Event
			if err := json.Unmarshal([]byte(data.String()), &e); err != nil {
				return fmt.Errorf("decode event %q: %w", data.String(), err)
			}
			data.Reset()
			if err := apply(e); err != nil {
				return err
			}
		case strings.HasPrefix(line, "data:"):
			data.WriteString(strings.TrimPrefix(strings.TrimPrefix(line, "data:"), " "))
		}
	}
}

// RefusedError is the daemon turning a request down with an HTTP status, as
// opposed to not being reached.
type RefusedError struct {
	Status int
	Err    error
}

func (e *RefusedError) Error() string { return e.Err.Error() }

func (e *RefusedError) Unwrap() error { return e.Err }

// DialTerm opens a terminal websocket on the daemon; path is under /v1/term/.
// ctx bounds the connection's life; only reaching the daemon is timed.
func (d *Daemon) DialTerm(parent context.Context, path string) (*websocket.Conn, error) {
	ctx, cancel := context.WithCancelCause(parent)
	connecting := time.AfterFunc(d.connectTimeout, func() {
		cancel(fmt.Errorf("no answer from the daemon within %s", d.connectTimeout))
	})
	conn, resp, err := websocket.Dial(ctx, d.cfg.URL+path, &websocket.DialOptions{
		HTTPClient: d.http,
		HTTPHeader: http.Header{"Authorization": {"Bearer " + d.cfg.Token}},
	})
	stillConnecting := connecting.Stop()
	if err != nil {
		cancel(nil)
		if resp != nil && resp.StatusCode != http.StatusSwitchingProtocols {
			body, _ := io.ReadAll(resp.Body)
			return nil, &RefusedError{Status: resp.StatusCode, Err: fmt.Errorf("open terminal: %w", Reply{Status: resp.StatusCode, Body: body}.err())}
		}
		if cause := context.Cause(ctx); !stillConnecting && cause != nil {
			return nil, fmt.Errorf("open terminal: %w", cause)
		}
		return nil, fmt.Errorf("reach the daemon at %s: %w", d.cfg.URL, err)
	}
	// The connection lives on ctx, so it is cancelled only with parent.
	context.AfterFunc(parent, func() { cancel(nil) })
	return conn, nil
}

func (d *Daemon) do(
	ctx context.Context,
	method, path string,
	body io.Reader,
) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, d.cfg.URL+path, body)
	if err != nil {
		return nil, fmt.Errorf("new request %s %s: %w", method, path, err)
	}
	req.Header.Set("Authorization", "Bearer "+d.cfg.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := d.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach the daemon at %s: %w", d.cfg.URL, err)
	}
	return resp, nil
}
