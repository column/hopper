package forward

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"strconv"
	"sync"
	"testing"
	"time"
)

const wait = 5 * time.Second

// box stands in for the daemon: a loopback server the dial reaches when the
// task links its port.
type box struct {
	port int

	mu     sync.Mutex
	linked map[string][]int
}

func newBox(t *testing.T) *box {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "box says %s", r.URL.Path)
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &box{port: ln.Addr().(*net.TCPAddr).Port, linked: map[string][]int{}}
}

func (b *box) link(taskID string, ports ...int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.linked[taskID] = ports
}

func (b *box) dial(ctx context.Context, taskID string, port int) (net.Conn, error) {
	b.mu.Lock()
	ok := slices.Contains(b.linked[taskID], port)
	b.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("task %s has no link to box:%d", taskID, port)
	}
	var d net.Dialer
	return d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

func (b *box) ports(_ context.Context, taskID string) ([]int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.linked[taskID]), nil
}

func get(port int, path string) (string, error) {
	return getAt("127.0.0.1", port, path)
}

func getAt(host string, port int, path string) (string, error) {
	c := http.Client{Timeout: wait, Transport: &http.Transport{DisableKeepAlives: true}}
	resp, err := c.Get("http://" + net.JoinHostPort(host, strconv.Itoa(port)) + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	return string(body), err
}

func startManager(t *testing.T, b *box) (*Manager, context.CancelFunc) {
	t.Helper()
	m := New(b.dial, b.ports)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- m.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(wait):
			t.Error("Run did not return after cancel")
		}
	})
	return m, cancel
}

func waitRefused(t *testing.T, port int) {
	t.Helper()
	deadline := time.Now().Add(wait)
	for time.Now().Before(deadline) {
		if _, err := get(port, "/"); err != nil {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("laptop port %d still forwards", port)
}

func TestALinkedBoxPortIsServedOnTheLaptop(t *testing.T) {
	b := newBox(t)
	b.link("t-1", b.port)
	m, _ := startManager(t, b)
	ctx := context.Background()

	local, err := m.Open(ctx, "t-1", b.port)
	if err != nil {
		t.Fatal(err)
	}
	if local == b.port {
		t.Fatalf("laptop port %d is the box server's own; the test shares one machine", local)
	}
	if got, err := get(local, "/app"); err != nil || got != "box says /app" {
		t.Errorf("through the forward: %q, %v", got, err)
	}
	if ipv6Loopback(t) {
		if got, err := getAt("::1", local, "/app"); err != nil || got != "box says /app" {
			t.Errorf("through the forward on ::1, where localhost may resolve: %q, %v", got, err)
		}
	}
	again, err := m.Open(ctx, "t-1", b.port)
	if err != nil || again != local {
		t.Errorf("opening it again: %d, %v; want the same port %d", again, err, local)
	}
}

func TestTheLaptopPortIsTheBoxsWhenFree(t *testing.T) {
	b := newBox(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	free := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	m, _ := startManager(t, b)
	// Nothing listens on free; the probe stands in for the daemon's answer.
	m.dial = func(context.Context, string, int) (net.Conn, error) {
		c1, c2 := net.Pipe()
		c2.Close()
		return c1, nil
	}
	local, err := m.Open(context.Background(), "t-1", free)
	if err != nil {
		t.Fatal(err)
	}
	if local != free {
		t.Errorf("laptop port %d, want the box's %d", local, free)
	}
}

func TestAnUnlinkedPortIsNeverForwarded(t *testing.T) {
	b := newBox(t)
	m, _ := startManager(t, b)
	if _, err := m.Open(context.Background(), "t-1", b.port); err == nil {
		t.Fatal("opened a port the task does not link")
	}
	m.mu.Lock()
	n := len(m.fwds)
	m.mu.Unlock()
	if n != 0 {
		t.Errorf("%d forwards after a refused open", n)
	}
}

func TestAForwardStopsOnceTheTaskNoLongerLinksIt(t *testing.T) {
	b := newBox(t)
	b.link("t-1", b.port)
	b.link("t-2", b.port)
	m, _ := startManager(t, b)
	ctx := context.Background()
	one, err := m.Open(ctx, "t-1", b.port)
	if err != nil {
		t.Fatal(err)
	}
	two, err := m.Open(ctx, "t-2", b.port)
	if err != nil {
		t.Fatal(err)
	}

	b.link("t-1")
	m.Wake("t-1")
	waitRefused(t, one)
	if got, err := get(two, "/"); err != nil || got != "box says /" {
		t.Errorf("another task's forward of the same port: %q, %v", got, err)
	}

	b.link("t-1", b.port)
	if _, err := m.Open(ctx, "t-1", b.port); err != nil {
		t.Fatalf("opening it again once linked again: %v", err)
	}
}

func TestStoppingHopperUpStopsEveryForward(t *testing.T) {
	b := newBox(t)
	b.link("t-1", b.port)
	m, cancel := startManager(t, b)
	local, err := m.Open(context.Background(), "t-1", b.port)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	waitRefused(t, local)
	deadline := time.Now().Add(wait)
	for {
		_, err := m.Open(context.Background(), "t-1", b.port)
		if err != nil && err.Error() == "hopper up is stopping" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Open after stopping: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func ipv6Loopback(t *testing.T) bool {
	t.Helper()
	ln, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

func TestAPortTakenOnEitherLoopbackIsNotReused(t *testing.T) {
	if !ipv6Loopback(t) {
		t.Skip("this machine has no IPv6 loopback")
	}
	// Another server on the laptop holds a port on ::1 only.
	other, err := net.Listen("tcp", "[::1]:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { other.Close() })
	port := other.Addr().(*net.TCPAddr).Port
	v4, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		t.Skipf("127.0.0.1:%d is taken too: %v", port, err)
	}
	v4.Close()
	m, _ := startManager(t, newBox(t))
	m.dial = func(context.Context, string, int) (net.Conn, error) {
		c1, c2 := net.Pipe()
		c2.Close()
		return c1, nil
	}
	local, err := m.Open(context.Background(), "t-1", port)
	if err != nil {
		t.Fatal(err)
	}
	if local == port {
		t.Errorf("reused port %d, which another server holds on ::1", local)
	}
}
