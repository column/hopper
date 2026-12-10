// Package forward serves a dev server on the box from a port on the laptop:
// each connection to the laptop port is carried to the box port through the
// daemon, which allows only ports a task's agents linked.
package forward

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"slices"
	"strconv"
	"sync"
	"syscall"
)

// listenTries is how many free ports Open tries when the box's own number is
// taken on the laptop, since one may be free on 127.0.0.1 but not on ::1.
const listenTries = 3

// DialFunc opens one connection to the port on the box for the task.
type DialFunc func(ctx context.Context, taskID string, port int) (net.Conn, error)

// LinkedFunc is the box ports the task still links; none once it closed.
type LinkedFunc func(ctx context.Context, taskID string) ([]int, error)

type key struct {
	task string
	port int
}

type forward struct {
	lns    []net.Listener
	local  int
	ctx    context.Context
	cancel context.CancelFunc
}

// Manager holds hopper up's forwards. Open starts one, and Wake has Run check
// a task's against what it still links.
type Manager struct {
	dial   DialFunc
	linked LinkedFunc
	listen func(addr string) (net.Listener, error)

	ctx    context.Context
	cancel context.CancelFunc
	conns  sync.WaitGroup
	wake   chan struct{}

	mu      sync.Mutex
	fwds    map[key]*forward
	pending map[string]bool
}

func New(dial DialFunc, linked LinkedFunc) *Manager {
	ctx, cancel := context.WithCancel(context.Background())
	return &Manager{
		dial:    dial,
		linked:  linked,
		listen:  func(addr string) (net.Listener, error) { return net.Listen("tcp", addr) },
		ctx:     ctx,
		cancel:  cancel,
		wake:    make(chan struct{}, 1),
		fwds:    map[key]*forward{},
		pending: map[string]bool{},
	}
}

// Open forwards a laptop port to the task's box port, or returns the one
// already doing so. The laptop port is the box's own number when it is free.
// It first opens one connection through the daemon, so a port the task does
// not link, or one nothing listens on, fails here with the daemon's reason.
func (m *Manager) Open(
	ctx context.Context,
	taskID string,
	port int,
) (int, error) {
	probe, err := m.dial(ctx, taskID, port)
	if err != nil {
		return 0, err
	}
	if err := probe.Close(); err != nil {
		slog.Debug("close the box port probe", "err", err)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ctx.Err(); err != nil {
		return 0, errors.New("hopper up is stopping")
	}
	k := key{taskID, port}
	if f, ok := m.fwds[k]; ok {
		return f.local, nil
	}
	lns, err := m.listenLoopback(port)
	for try := 0; err != nil && try < listenTries; try++ {
		lns, err = m.listenLoopback(0)
	}
	if err != nil {
		return 0, fmt.Errorf("listen for box:%d on the laptop: %w", port, err)
	}
	fctx, cancel := context.WithCancel(m.ctx)
	f := &forward{lns: lns, local: lns[0].Addr().(*net.TCPAddr).Port, ctx: fctx, cancel: cancel}
	m.fwds[k] = f
	for _, ln := range lns {
		m.conns.Go(func() { m.serve(k, f, ln) })
	}
	slog.Info("forwarding a box port", "task", taskID, "box_port", port, "laptop_port", f.local)
	return f.local, nil
}

// listenLoopback listens on port, or a free one for 0, on both loopback
// addresses: the page sends the browser to localhost, which may be either,
// and another server on the laptop holding the port on one of them must not
// answer in the box's place. A laptop without IPv6 gets 127.0.0.1 alone.
func (m *Manager) listenLoopback(port int) ([]net.Listener, error) {
	v4, err := m.listen(net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return nil, err
	}
	port = v4.Addr().(*net.TCPAddr).Port
	v6, err := m.listen(net.JoinHostPort("::1", strconv.Itoa(port)))
	switch {
	case err == nil:
		return []net.Listener{v4, v6}, nil
	case errors.Is(err, syscall.EADDRNOTAVAIL) || errors.Is(err, syscall.EAFNOSUPPORT):
		return []net.Listener{v4}, nil
	default:
		v4.Close()
		return nil, err
	}
}

func (m *Manager) serve(
	k key,
	f *forward,
	ln net.Listener,
) {
	for {
		c, err := ln.Accept()
		if err != nil {
			if f.ctx.Err() == nil {
				slog.Warn("box port forward stopped accepting", "task", k.task, "box_port", k.port, "err", err)
			}
			return
		}
		m.conns.Go(func() { m.carry(k, f, c) })
	}
}

func (m *Manager) carry(
	k key,
	f *forward,
	c net.Conn,
) {
	defer c.Close()
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	up, err := m.dial(ctx, k.task, k.port)
	if err != nil {
		slog.Warn("reach a box port", "task", k.task, "box_port", k.port, "err", err)
		return
	}
	defer up.Close()
	stop := context.AfterFunc(ctx, func() {
		c.Close()
		up.Close()
	})
	defer stop()
	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(up, c)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(c, up)
		done <- struct{}{}
	}()
	<-done
	c.Close()
	up.Close()
	<-done
}

// Wake has Run check the task's forwards, if it has any.
func (m *Manager) Wake(taskID string) {
	m.mu.Lock()
	has := slices.ContainsFunc(m.keys(), func(k key) bool { return k.task == taskID })
	if has {
		m.pending[taskID] = true
	}
	m.mu.Unlock()
	if has {
		m.signal()
	}
}

// WakeAll has Run check every task's forwards, as after the daemon was
// unreachable for a while.
func (m *Manager) WakeAll() {
	m.mu.Lock()
	for _, k := range m.keys() {
		m.pending[k.task] = true
	}
	m.mu.Unlock()
	m.signal()
}

func (m *Manager) signal() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Run checks the tasks Wake named until ctx is done, then stops every
// forward and waits for their connections.
func (m *Manager) Run(ctx context.Context) error {
	defer m.Close()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-m.wake:
		}
		m.mu.Lock()
		tasks := make([]string, 0, len(m.pending))
		for t := range m.pending {
			tasks = append(tasks, t)
		}
		clear(m.pending)
		m.mu.Unlock()
		for _, t := range tasks {
			m.Check(ctx, t)
		}
	}
}

// Check stops the task's forwards whose port it no longer links, and all of
// them once it closed. If the daemon cannot say, they stay; the daemon still
// refuses each new connection to a port no longer linked.
func (m *Manager) Check(ctx context.Context, taskID string) {
	ports, err := m.linked(ctx, taskID)
	if err != nil {
		slog.Warn("check a task's box port forwards", "task", taskID, "err", err)
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, k := range m.keys() {
		if k.task == taskID && !slices.Contains(ports, k.port) {
			m.stop(k)
		}
	}
}

// Close stops every forward and waits for their connections to end.
func (m *Manager) Close() {
	m.mu.Lock()
	m.cancel()
	for _, k := range m.keys() {
		m.stop(k)
	}
	m.mu.Unlock()
	m.conns.Wait()
}

func (m *Manager) stop(k key) {
	f := m.fwds[k]
	delete(m.fwds, k)
	f.cancel()
	for _, ln := range f.lns {
		if err := ln.Close(); err != nil {
			slog.Debug("close a box port forward", "err", err)
		}
	}
	slog.Info("stopped forwarding a box port", "task", k.task, "box_port", k.port, "laptop_port", f.local)
}

func (m *Manager) keys() []key {
	keys := make([]key, 0, len(m.fwds))
	for k := range m.fwds {
		keys = append(keys, k)
	}
	return keys
}
