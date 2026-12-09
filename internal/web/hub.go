package web

import (
	"context"
	"sync"

	"github.com/column/hopper/internal/client"
	"github.com/column/hopper/internal/store"
)

const subscriberBuffer = 64

type PageEventType string

const (
	PageLink    PageEventType = "link"
	PageChange  PageEventType = "change"
	PageBastion PageEventType = "bastion"
	// PageRuns tells the page that a run on this laptop changed: a decision,
	// a step starting or ending, or its progress.
	PageRuns PageEventType = "runs"
)

// Change tells the page that the daemon recorded something, so it reads the
// queue or the task again.
type Change struct {
	Seq    int64           `json:"seq"`
	TaskID string          `json:"task_id,omitempty"`
	Type   store.EventType `json:"type"`
}

type PageEvent struct {
	Type PageEventType
	Data any
}

// Hub fans events out to every open page. A page that falls behind is
// dropped; its EventSource reconnects and it reads everything again.
type Hub struct {
	mu   sync.Mutex
	subs map[chan PageEvent]struct{}
	link client.Link
}

func NewHub() *Hub {
	return &Hub{subs: map[chan PageEvent]struct{}{}}
}

func (h *Hub) Subscribe() (<-chan PageEvent, client.Link, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan PageEvent, subscriberBuffer)
	h.subs[ch] = struct{}{}
	return ch, h.link, func() { h.drop(ch) }
}

func (h *Hub) SetLink(l client.Link) {
	h.mu.Lock()
	h.link = l
	h.mu.Unlock()
	h.publish(PageEvent{Type: PageLink, Data: l})
}

func (h *Hub) Apply(_ context.Context, e store.Event) error {
	h.publish(PageEvent{Type: PageChange, Data: Change{Seq: e.Seq, TaskID: e.TaskID, Type: e.Type}})
	return nil
}

// Bastion tells every page the bastion's new status.
func (h *Hub) Bastion(st any) {
	h.publish(PageEvent{Type: PageBastion, Data: st})
}

func (h *Hub) RunsChanged() {
	h.publish(PageEvent{Type: PageRuns, Data: struct{}{}})
}

func (h *Hub) publish(e PageEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- e:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

func (h *Hub) drop(ch chan PageEvent) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.subs[ch]; ok {
		delete(h.subs, ch)
		close(ch)
	}
}
