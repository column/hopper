package client

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/column/hopper/internal/api"
)

const defaultTimeout = 30 * time.Second

var ErrDaemonNotRunning = errors.New("hopper daemon is not running")

type Client struct {
	socketPath string
	nextID     atomic.Int64
}

func New(socketPath string) *Client {
	return &Client{socketPath: socketPath}
}

func (c *Client) Call(
	ctx context.Context,
	method string,
	params, out any,
) error {
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultTimeout)
		defer cancel()
	}

	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "unix", c.socketPath)
	if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return fmt.Errorf("%w (no daemon listening on %s; start one with `hopper daemon`)", ErrDaemonNotRunning, c.socketPath)
	}
	if err != nil {
		return fmt.Errorf("connect to %s: %w", c.socketPath, err)
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Now()) })
	defer stop()

	req := api.Request{ID: c.nextID.Add(1), Method: method}
	if params != nil {
		if req.Params, err = json.Marshal(params); err != nil {
			return fmt.Errorf("encode %s params: %w", method, err)
		}
	}
	if err := json.NewEncoder(conn).Encode(req); err != nil {
		return callError(ctx, method, "send", err)
	}

	line, err := bufio.NewReader(conn).ReadBytes('\n')
	if err != nil {
		return callError(ctx, method, "read response", err)
	}
	var resp api.Response
	if err := json.Unmarshal(line, &resp); err != nil {
		return fmt.Errorf("decode %s response: %w", method, err)
	}
	if resp.Error != nil {
		return fmt.Errorf("%s: %w", method, resp.Error)
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(resp.Result, out); err != nil {
		return fmt.Errorf("decode %s result: %w", method, err)
	}
	return nil
}

func callError(
	ctx context.Context,
	method, step string,
	err error,
) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return fmt.Errorf("%s %s: %w", method, step, ctxErr)
	}
	return fmt.Errorf("%s %s: %w", method, step, err)
}
