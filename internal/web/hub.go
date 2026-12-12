package web

import (
	"context"
	"sync"

	"github.com/column/hopper/internal/approve"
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
	PageRuns    PageEventType = "runs"
	PageTailnet PageEventType = "tailnet"
	// PageUpdate tells the page the daemon runs a build this hopper up is not,
	// and whether hopper up could update itself to it.
	PageUpdate PageEventType = "update"
	// PageRunGrants tells the page that a grant or grant request changed: a
	// decision, a run counted against a grant, or a revoke.
	PageRunGrants PageEventType = "run_grants"
)

// Update is a daemon build this hopper up has not caught up with. Error says
// why it could not update itself; the page then asks Ben to restart it.
type Update struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	Error   string `json:"error,omitempty"`
	// Waiting says hopper up has the build and restarts into it once the
	// run in flight ends; nothing is asked of Ben.
	Waiting bool `json:"waiting,omitempty"`
}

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
	mu      sync.Mutex
	subs    map[chan PageEvent]struct{}
	link    client.Link
	tailnet *approve.TailnetView
	update  *Update
}

func NewHub() *Hub {
	return &Hub{subs: map[chan PageEvent]struct{}{}}
}

// Subscribe returns the events to come and the ones a page needs first: the
// daemon link and, once known, the tailnet.
func (h *Hub) Subscribe() (<-chan PageEvent, []PageEvent, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch := make(chan PageEvent, subscriberBuffer)
	h.subs[ch] = struct{}{}
	first := []PageEvent{{Type: PageLink, Data: h.link}}
	if h.tailnet != nil {
		first = append(first, PageEvent{Type: PageTailnet, Data: *h.tailnet})
	}
	if h.update != nil {
		first = append(first, PageEvent{Type: PageUpdate, Data: *h.update})
	}
	return ch, first, func() { h.drop(ch) }
}

func (h *Hub) SetTailnet(v approve.TailnetView) {
	h.mu.Lock()
	h.tailnet = &v
	h.mu.Unlock()
	h.publish(PageEvent{Type: PageTailnet, Data: v})
}

// SetUpdate tells every page about a daemon build hopper up has not caught
// up with, or with nil that it has.
func (h *Hub) SetUpdate(u *Update) {
	h.mu.Lock()
	same := (h.update == nil && u == nil) || (h.update != nil && u != nil && *h.update == *u)
	h.update = u
	h.mu.Unlock()
	if same {
		return
	}
	var data any = struct{}{}
	if u != nil {
		data = *u
	}
	h.publish(PageEvent{Type: PageUpdate, Data: data})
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

func (h *Hub) GrantsChanged() {
	h.publish(PageEvent{Type: PageRunGrants, Data: struct{}{}})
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
