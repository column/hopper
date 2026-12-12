package workflow

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"time"

	"github.com/column/hopper/internal/store"
	"github.com/column/hopper/internal/task"
)

const MessageLookServer store.MessageKind = "look_server"

// boxProbeFresh is how long a probe of a task's box ports stands for its
// look card: a card raised later than that waits for a new probe.
const boxProbeFresh = time.Minute

// boxDialTimeout bounds one dial of a box port.
const boxDialTimeout = time.Second

// boxProbe is when a task's box ports were dialed, and which answered.
type boxProbe struct {
	at   time.Time
	live map[int]bool
}

// dialLocalPort reports whether a server accepts connections on port on
// this machine.
func dialLocalPort(ctx context.Context, port int) error {
	ctx, cancel := context.WithTimeout(ctx, boxDialTimeout)
	defer cancel()
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("dial box port %d: %w", port, err)
	}
	return conn.Close()
}

// probeBox dials the box ports the task links and records which answer, for
// a look card raised in a transaction soon after: a dial never runs inside
// one. A task without box links is not dialed.
func (s *Service) probeBox(ctx context.Context, taskID string) {
	events, err := s.store.LinkEvents(ctx, taskID)
	if err != nil {
		slog.Warn("read the task's links to dial its box ports", "task", taskID, "err", err)
		return
	}
	live := map[int]bool{}
	for _, l := range task.FoldLinks(linkChanges(events)) {
		if l.BoxPort == 0 {
			continue
		}
		err := s.dialBox(ctx, l.BoxPort)
		live[l.BoxPort] = err == nil
		if err != nil {
			slog.Info("a linked box port does not answer", "task", taskID, "url", l.URL, "err", err)
		}
	}
	if len(live) == 0 {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.boxProbes == nil {
		s.boxProbes = map[string]boxProbe{}
	}
	s.boxProbes[taskID] = boxProbe{at: s.now(), live: live}
}

// liveBoxLink reports whether the task links a server on the box that
// answered its last probe, within boxProbeFresh; when it links one that did
// not, dead is its URL.
func (s *Service) liveBoxLink(ctx context.Context, tx store.Tx, taskID string) (live bool, dead string, err error) {
	events, err := tx.LinkEvents(ctx, taskID)
	if err != nil {
		return false, "", err
	}
	s.mu.Lock()
	probe, probed := s.boxProbes[taskID]
	s.mu.Unlock()
	fresh := probed && s.now().Sub(probe.at) <= boxProbeFresh
	for _, l := range task.FoldLinks(linkChanges(events)) {
		if l.BoxPort == 0 {
			continue
		}
		if fresh && probe.live[l.BoxPort] {
			return true, "", nil
		}
		dead = l.URL
	}
	return false, dead, nil
}

// askForDevServer holds a look ticket's card for a dev server: Ben's review
// waits on the coder, who is asked to start one and link it, and the end of
// its turn raises the card. The coder is asked once a round: a turn that
// ends without a live link leaves the review waiting on it, rather than
// start another turn after turn. dead is a linked URL that did not answer.
func (s *Service) askForDevServer(ctx context.Context, tx store.Tx, taskID, dead string) error {
	l, err := tx.GetLoop(ctx, taskID)
	if err != nil {
		return err
	}
	l.Phase = store.LoopPhaseBen
	l.WaitingOn = store.WaitingOnCoder
	if err := tx.SaveLoop(ctx, l); err != nil {
		return err
	}
	if _, err := tx.UpdateWaits(ctx, taskID, map[store.WaitKind][]store.Wait{
		store.WaitDevServer: {{Key: taskID, Reason: ReasonDevServer}},
	}); err != nil {
		return err
	}
	asked, err := askedForDevServer(ctx, tx, taskID)
	if err != nil {
		return err
	}
	if asked {
		slog.Warn("a look ticket's coder ended its turn without a live dev server linked; Ben's look card waits for one", "task", taskID, "dead", dead)
		return nil
	}
	slog.Info("a look ticket has no live dev server linked; asked its coder for one before Ben's card", "task", taskID, "dead", dead)
	return s.Queue(ctx, tx, store.Message{TaskID: taskID, Role: store.SessionRoleMain, Kind: MessageLookServer, Body: lookNeedsServer(dead)})
}

// ReasonDevServer is the state line of a look ticket whose card waits for a
// dev server.
const ReasonDevServer = "Waiting on a dev server for your look"

// endDevServerWait ends the task's wait for a dev server: its look card is
// raised, or the review it was held for is over.
func endDevServerWait(ctx context.Context, tx store.Tx, taskID string) error {
	_, err := tx.UpdateWaits(ctx, taskID, map[store.WaitKind][]store.Wait{store.WaitDevServer: nil})
	return err
}

// askedForDevServer reports whether the coder was asked for a dev server
// since the review loop's last step.
func askedForDevServer(ctx context.Context, tx store.Tx, taskID string) (bool, error) {
	events, err := tx.CurrentLoopEvents(ctx, taskID)
	if err != nil || len(events) == 0 {
		return false, err
	}
	asks, err := tx.ListMessages(ctx, store.MessageFilter{TaskID: taskID, Kind: MessageLookServer, Since: events[len(events)-1].CreatedAt})
	return len(asks) > 0, err
}
