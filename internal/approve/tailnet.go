package approve

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/column/hopper/internal/tailnet"
)

const (
	tailnetPoll       = 3 * time.Second
	defaultSwitchTime = 5 * time.Second
	// hostWait is how long hopper stays on a tailnet it switched to while
	// the runs' hosts do not resolve there, before it switches back.
	hostWait = time.Minute
	// passiveGrace is how long allowlisted runs may keep the laptop on a
	// tailnet hopper switched to once the runs Ben approved are done.
	passiveGrace = 30 * time.Second
	// stepEstimate is a guess at one step's length, for telling Ben how long
	// a switch keeps him off the main tailnet.
	stepEstimate = 10 * time.Second
)

type Tailscale interface {
	Current(ctx context.Context) (tailnet.Status, error)
	Switch(ctx context.Context, name tailnet.Name) error
	WaitReady(ctx context.Context, name tailnet.Name, hosts []string) error
	Resolve(ctx context.Context, hosts []string) error
}

// TailnetView is the laptop's tailnet as the page shows it: where it is,
// a switch hopper made, a switch it is about to make, and the runs waiting
// for a tailnet.
type TailnetView struct {
	Current  tailnet.Name    `json:"current,omitempty"`
	Home     tailnet.Name    `json:"home"`
	Mode     tailnet.Mode    `json:"mode"`
	Switched *tailnet.Record `json:"switched,omitempty"`
	// Batch is the runs on the tailnet hopper switched to.
	Batch   []string       `json:"batch,omitempty"`
	Pending *PendingSwitch `json:"pending,omitempty"`
	Waiting []WaitingRun   `json:"waiting,omitempty"`
	// Held is how many steps of reads with no card wait for the PCI
	// tailnet, which Ben's key releases; HeldRuns are their runs.
	Held     int      `json:"held,omitempty"`
	HeldRuns []string `json:"held_runs,omitempty"`
	Error    string   `json:"error,omitempty"`
}

// PendingSwitch is a switch away from the main tailnet that runs are
// waiting for. Everything on the laptop that uses the main tailnet drops
// for about DropSeconds.
type PendingSwitch struct {
	To          tailnet.Name `json:"to"`
	Runs        []string     `json:"runs"`
	DropSeconds int          `json:"drop_seconds"`
	NeedsClick  bool         `json:"needs_click"`
	Switching   bool         `json:"switching"`
}

type WaitingRun struct {
	RunID   string       `json:"run_id"`
	Tailnet tailnet.Name `json:"tailnet"`
	Reason  string       `json:"reason"`
}

type waiter struct {
	need    tailnet.Name
	hosts   []string
	steps   int
	since   time.Time
	granted chan struct{}
	// unresolved is why its hosts do not resolve on the tailnet it needs,
	// which the laptop has been on since hostsSince.
	unresolved string
	hostsSince time.Time
	// passive is an allowlisted pci run, which Ben has not seen: it runs
	// when the laptop is on its tailnet but never causes a switch or keeps
	// the laptop there.
	passive bool
	// released is a passive run Ben's key let go: it counts as his click
	// for the next switch to its tailnet.
	released bool
	// held closes once a passive run waits with the laptop off its tailnet.
	held      chan struct{}
	heldNoted bool
}

// switcher is the only code that switches the laptop's tailnet. A run holds
// the tailnet its site needs while its approved steps run; runs for one
// tailnet share it, and the laptop switches only when no run holds the
// tailnet it is on. hopper switches away from the main tailnet only, and
// switches back only from a tailnet it switched to: a tailnet Ben chose
// himself stays until he leaves it.
type switcher struct {
	ts           Tailscale
	recordPath   string
	settingsPath string
	published    func(TailnetView)
	switchedBack func()
	poll         time.Duration
	hostWait     time.Duration
	passiveGrace time.Duration
	now          func() time.Time
	wake         chan struct{}

	mu      sync.Mutex
	current tailnet.Status
	readErr string
	// switchErr is why the last switch failed, kept until one succeeds or
	// no run needs one.
	switchErr string
	record    *tailnet.Record
	mode      tailnet.Mode
	holders   map[string]tailnet.Name
	// passive is the holders that are allowlisted runs, which keep the
	// laptop on a tailnet hopper switched to for passiveGrace at most after
	// the runs Ben approved, from lingerSince.
	passive     map[string]bool
	lingerSince time.Time
	// steady is the runs running a step that needs no tailnet, which no
	// switch may cut across.
	steady  map[string]bool
	waiters map[string]*waiter
	// switched is open while a switch is under way, and nil otherwise.
	switched chan struct{}
	// confirmed is the tailnet Ben clicked to switch to, used by the next
	// switch to it.
	confirmed tailnet.Name
	// askAgain is set when Ben changes the tailnet while runs need one, or a
	// switch fails, so the next switch waits for his click even when the
	// mode is automatic.
	askAgain   bool
	switching  tailnet.Name
	switchTime time.Duration
	// publishing guards last, the view the page was last sent.
	publishing sync.Mutex
	last       []byte
}

func newSwitcher(
	ts Tailscale,
	recordPath, settingsPath string,
	published func(TailnetView),
	switchedBack func(),
) *switcher {
	return &switcher{
		ts:           ts,
		recordPath:   recordPath,
		settingsPath: settingsPath,
		published:    published,
		switchedBack: switchedBack,
		poll:         tailnetPoll,
		hostWait:     hostWait,
		passiveGrace: passiveGrace,
		now:          time.Now,
		wake:         make(chan struct{}, 1),
		mode:         tailnet.ModeAsk,
		holders:      map[string]tailnet.Name{},
		passive:      map[string]bool{},
		steady:       map[string]bool{},
		waiters:      map[string]*waiter{},
		switchTime:   defaultSwitchTime,
	}
}

// load reads the switch an earlier hopper up made, if it left one, and the
// mode Ben chose.
func (w *switcher) load() error {
	record, err := tailnet.LoadRecord(w.recordPath)
	if err != nil {
		return err
	}
	mode, err := tailnet.LoadMode(w.settingsPath)
	if err != nil {
		return err
	}
	w.mu.Lock()
	w.record, w.mode = record, mode
	w.mu.Unlock()
	return nil
}

// run decides every poll and whenever a run asks for or lets go of a
// tailnet. A switch hopper made before a crash is undone on the first pass,
// since no run holds it.
func (w *switcher) run(ctx context.Context) {
	ticker := time.NewTicker(w.poll)
	defer ticker.Stop()
	for {
		for w.step(ctx) {
		}
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		case <-ticker.C:
		}
	}
}

// undo switches back from a tailnet hopper switched to, as hopper up stops.
func (w *switcher) undo(ctx context.Context) {
	w.mu.Lock()
	switched := w.record != nil
	w.mu.Unlock()
	if switched {
		w.step(ctx)
	}
}

func (w *switcher) poke() {
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// acquire waits until the laptop is on the tailnet for run id, and holds it
// there until release. A run that already holds a tailnet waits again in
// the same step, so it never looks finished to a decision in between.
func (w *switcher) acquire(
	ctx context.Context,
	id string,
	need tailnet.Name,
	hosts []string,
	steps int,
	passive bool,
	onHeld func(),
) error {
	wt := &waiter{
		need: need, hosts: hosts, steps: steps, since: w.now(),
		granted: make(chan struct{}), held: make(chan struct{}), passive: passive,
	}
	w.mu.Lock()
	w.dropHolderLocked(id)
	w.waiters[id] = wt
	w.mu.Unlock()
	w.poke()
	w.publish()
	held := wt.held
	for {
		select {
		case <-wt.granted:
			return nil
		case <-held:
			held = nil
			onHeld()
		case <-ctx.Done():
			w.mu.Lock()
			delete(w.waiters, id)
			w.dropHolderLocked(id)
			w.mu.Unlock()
			w.poke()
			return ctx.Err()
		}
	}
}

// stay waits out a switch under way, then keeps the laptop on its
// tailnet, whichever it is, until release.
func (w *switcher) stay(ctx context.Context, id string) error {
	for {
		w.mu.Lock()
		switched := w.switched
		if switched == nil {
			w.steady[id] = true
			w.mu.Unlock()
			return nil
		}
		w.mu.Unlock()
		select {
		case <-switched:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (w *switcher) release(id string) {
	w.mu.Lock()
	w.dropHolderLocked(id)
	delete(w.steady, id)
	w.mu.Unlock()
	w.poke()
	w.publish()
}

// on reports whether the laptop is on the tailnet now, so a step never
// starts on another.
func (w *switcher) on(ctx context.Context, need tailnet.Name) bool {
	st, err := w.ts.Current(ctx)
	return err == nil && st.Tailnet == need && st.Running()
}

type switchAction struct {
	to    tailnet.Name
	back  bool
	hosts []string
	// gaveUp is why runs on the tailnet hopper is leaving could not start.
	gaveUp string
}

// step reads the tailnet, lets runs on it go once their hosts resolve, and
// makes at most one switch. It reports whether it switched, so the caller
// decides again at once.
func (w *switcher) step(ctx context.Context) bool {
	st, err := w.ts.Current(ctx)
	w.mu.Lock()
	if err != nil {
		w.readErr = err.Error()
		w.mu.Unlock()
		w.publish()
		return false
	}
	w.readErr = ""
	w.observe(st)
	candidates := w.onCurrent()
	w.mu.Unlock()
	resolved := w.resolve(ctx, candidates)
	w.mu.Lock()
	w.grant(resolved)
	w.noteHeld()
	action, ok := w.plan()
	if ok {
		w.switched = make(chan struct{})
	}
	w.mu.Unlock()
	w.publish()
	if !ok {
		return false
	}
	defer func() {
		w.mu.Lock()
		close(w.switched)
		w.switched = nil
		w.mu.Unlock()
	}()
	if action.back {
		return w.switchBack(ctx, action)
	}
	return w.switchAway(ctx, action)
}

// observe notices a tailnet change hopper did not make. w.mu is held.
func (w *switcher) observe(st tailnet.Status) {
	previous := w.current.Tailnet
	w.current = st
	busy := len(w.holders)-len(w.passive)+w.activeWaiters() > 0
	switch {
	case w.record != nil && st.Tailnet != "" && st.Tailnet != w.record.To:
		slog.Info("the tailnet was changed from the one hopper switched to; hopper leaves it as it is", "switched_to", w.record.To, "now", st.Tailnet)
		w.record = nil
		if err := tailnet.ClearRecord(w.recordPath); err != nil {
			slog.Error("clear the tailnet switch record", "err", err)
		}
		w.askAgain = w.askAgain || busy
	case w.record == nil && previous != "" && st.Tailnet != previous && busy:
		slog.Info("Ben changed the tailnet while runs need one; the next switch waits for his click", "from", previous, "to", st.Tailnet)
		w.askAgain = true
	}
	if !busy {
		w.askAgain, w.confirmed, w.switchErr = false, "", ""
	}
	if st.Tailnet != previous {
		for _, wt := range w.waiters {
			wt.unresolved, wt.hostsSince = "", time.Time{}
		}
	}
}

// onCurrent is the runs waiting for the tailnet the laptop is on. w.mu is
// held.
func (w *switcher) onCurrent() []*waiter {
	if !w.current.Running() {
		return nil
	}
	var on []*waiter
	for _, wt := range w.waiters {
		if wt.need == w.current.Tailnet {
			on = append(on, wt)
		}
	}
	return on
}

// resolve checks each run's hosts, outside w.mu since lookups take time.
func (w *switcher) resolve(ctx context.Context, waiters []*waiter) map[*waiter]error {
	checked := make(map[*waiter]error, len(waiters))
	for _, wt := range waiters {
		if len(wt.hosts) == 0 {
			checked[wt] = nil
			continue
		}
		checked[wt] = w.ts.Resolve(ctx, wt.hosts)
	}
	return checked
}

// grant lets each run waiting for the current tailnet hold it once its
// hosts resolve there, so a step never starts before its cluster can be
// reached. w.mu is held.
func (w *switcher) grant(resolved map[*waiter]error) {
	for id, wt := range w.waiters {
		err, checked := resolved[wt]
		if !checked || wt.need != w.current.Tailnet {
			continue
		}
		if err != nil {
			wt.unresolved = err.Error()
			if wt.hostsSince.IsZero() {
				wt.hostsSince = w.now()
			}
			continue
		}
		w.holders[id] = wt.need
		if wt.passive {
			w.passive[id] = true
		}
		delete(w.waiters, id)
		close(wt.granted)
	}
}

// noteHeld tells each passive run the laptop is off its tailnet that it is
// held. w.mu is held.
func (w *switcher) noteHeld() {
	for _, wt := range w.waiters {
		if wt.passive && !wt.heldNoted && wt.need != w.current.Tailnet {
			wt.heldNoted = true
			close(wt.held)
		}
	}
}

// hostsPending is whether a run still waits for its hosts to resolve on a
// tailnet hopper switched to, within hostWait. w.mu is held.
func (w *switcher) hostsPending(name tailnet.Name) (bool, string) {
	gaveUp := ""
	for _, wt := range w.waiters {
		if wt.need != name || wt.passive {
			continue
		}
		if wt.hostsSince.IsZero() || w.now().Sub(wt.hostsSince) < w.hostWait {
			return true, ""
		}
		gaveUp = fmt.Sprintf("the runs' hosts did not resolve within %s: %s", w.hostWait, wt.unresolved)
	}
	return false, gaveUp
}

// plan is the switch to make now, if any. Once every run waiting for the
// current tailnet holds it, the laptop can switch only when none of them
// still does. A switch hopper made is undone whatever state Tailscale is in
// there, so a profile that needs a login never strands the laptop on it.
// w.mu is held.
func (w *switcher) plan() (switchAction, bool) {
	current := w.current.Tailnet
	if w.holdersOn(current) > 0 || len(w.steady) > 0 {
		w.lingerSince = time.Time{}
		return switchAction{}, false
	}
	if w.lingering(current) {
		return switchAction{}, false
	}
	if w.record != nil {
		if !w.current.Running() {
			return switchAction{to: w.record.From, back: true, gaveUp: fmt.Sprintf("Tailscale is %s on %s", w.current.State, w.record.To)}, true
		}
		pending, gaveUp := w.hostsPending(current)
		if pending {
			return switchAction{}, false
		}
		return switchAction{to: w.record.From, back: true, gaveUp: gaveUp}, true
	}
	if !w.current.Running() || current != tailnet.Main {
		return switchAction{}, false
	}
	to := w.nextAway()
	if to == "" || (w.needsClick() && !w.clicked(to)) {
		return switchAction{}, false
	}
	return switchAction{to: to, hosts: w.hostsFor(to)}, true
}

func (w *switcher) switchAway(ctx context.Context, action switchAction) bool {
	record := tailnet.Record{From: tailnet.Main, To: action.to, At: w.now()}
	w.mu.Lock()
	w.switching, w.confirmed = action.to, ""
	for _, wt := range w.waiters {
		wt.released = false
	}
	w.mu.Unlock()
	w.publish()
	defer func() {
		w.mu.Lock()
		w.switching = ""
		w.mu.Unlock()
		w.publish()
	}()
	if err := tailnet.SaveRecord(w.recordPath, record); err != nil {
		w.failed(fmt.Errorf("record the switch before making it: %w", err))
		return false
	}
	start := w.now()
	slog.Info("switching tailnet for approved runs", "from", record.From, "to", record.To, "hosts", action.hosts)
	if err := w.ts.Switch(ctx, action.to); err != nil && !w.switchedAnyway(ctx, record, err) {
		return false
	}
	w.mu.Lock()
	w.record, w.current.Tailnet, w.askAgain, w.switchErr = &record, action.to, false, ""
	for _, wt := range w.waiters {
		if wt.need == action.to {
			wt.unresolved, wt.hostsSince = "", start
		}
	}
	w.mu.Unlock()
	if err := w.ts.WaitReady(ctx, action.to, action.hosts); err != nil {
		slog.Warn("the tailnet is not ready; runs wait for their hosts until hopper gives up", "tailnet", action.to, "err", err)
	}
	w.mu.Lock()
	w.switchTime = w.now().Sub(start)
	w.mu.Unlock()
	slog.Info("switched tailnet", "to", action.to, "took", w.now().Sub(start).Round(time.Millisecond))
	return true
}

// switchedAnyway decides what a failed switch away did. The CLI can fail
// after Tailscale switched, so the record of the switch is cleared only
// once the laptop is known to still be off the tailnet; if it cannot be
// told, the record stays so the switch is undone either way.
func (w *switcher) switchedAnyway(
	ctx context.Context,
	record tailnet.Record,
	switchErr error,
) bool {
	st, err := w.ts.Current(context.WithoutCancel(ctx))
	switch {
	case err == nil && st.Tailnet == record.To:
		slog.Warn("tailscale switch failed, but the laptop is on the tailnet; hopper owns the switch", "to", record.To, "err", switchErr)
		return true
	case err == nil:
		if clearErr := tailnet.ClearRecord(w.recordPath); clearErr != nil {
			slog.Error("clear the tailnet switch record", "err", clearErr)
		}
		w.failed(fmt.Errorf("switch to %s: %w", record.To, switchErr))
	default:
		w.mu.Lock()
		w.record = &record
		w.mu.Unlock()
		w.failed(fmt.Errorf("switch to %s: %w; the tailnet cannot be read to tell whether it switched (%v), so hopper keeps the switch to undo", record.To, switchErr, err))
	}
	return false
}

func (w *switcher) switchBack(ctx context.Context, action switchAction) bool {
	to := action.to
	slog.Info("switching back to the tailnet hopper switched from", "to", to)
	if err := w.ts.Switch(ctx, to); err != nil {
		st, readErr := w.ts.Current(context.WithoutCancel(ctx))
		if readErr != nil || st.Tailnet != to {
			w.failed(fmt.Errorf("switch back to %s: %w", to, err))
			return false
		}
		slog.Warn("tailscale switch failed, but the laptop is back on the tailnet", "to", to, "err", err)
	}
	if err := tailnet.ClearRecord(w.recordPath); err != nil {
		slog.Error("clear the tailnet switch record", "err", err)
	}
	w.mu.Lock()
	w.record, w.current.Tailnet, w.switchErr = nil, to, ""
	w.mu.Unlock()
	w.switchedBack()
	if action.gaveUp != "" {
		w.failed(fmt.Errorf("hopper switched back: %s", action.gaveUp))
	}
	w.publish()
	return true
}

func (w *switcher) failed(err error) {
	slog.Error("tailnet switch failed; the next one waits for a click", "err", err)
	w.mu.Lock()
	w.switchErr, w.askAgain = err.Error(), true
	w.mu.Unlock()
	w.publish()
}

// releaseHeld is Ben's key: every read with no card held for the PCI
// tailnet becomes a run he approved, joins the next PCI batch, and the
// switch to it is confirmed, whatever the mode. It reports how many runs it
// released.
func (w *switcher) releaseHeld() (int, error) {
	w.mu.Lock()
	n := 0
	for _, wt := range w.waiters {
		if wt.passive && wt.need == tailnet.PCI {
			wt.passive, wt.released = false, true
			n++
		}
	}
	w.mu.Unlock()
	if n == 0 {
		return 0, refused("no read is held for %s", tailnet.PCI)
	}
	w.poke()
	w.publish()
	return n, nil
}

// confirm is Ben's click to switch to a tailnet runs are waiting for.
func (w *switcher) confirm(to tailnet.Name) error {
	w.mu.Lock()
	pending := w.pendingLocked()
	if pending == nil || pending.To != to {
		w.mu.Unlock()
		return refused("no run is waiting to switch to %s", to)
	}
	w.confirmed = to
	w.mu.Unlock()
	slog.Info("Ben confirmed the tailnet switch", "to", to)
	w.poke()
	w.publish()
	return nil
}

func (w *switcher) setMode(mode tailnet.Mode) error {
	w.mu.Lock()
	if err := tailnet.SaveMode(w.settingsPath, mode); err != nil {
		w.mu.Unlock()
		return err
	}
	w.mode = mode
	w.mu.Unlock()
	slog.Info("tailnet switch mode set", "mode", mode)
	w.poke()
	w.publish()
	return nil
}

// lingering is whether allowlisted runs still within passiveGrace hold the
// tailnet hopper switched to. w.mu is held.
func (w *switcher) lingering(current tailnet.Name) bool {
	passive := 0
	for id := range w.passive {
		if w.holders[id] == current {
			passive++
		}
	}
	if w.record == nil || passive == 0 {
		w.lingerSince = time.Time{}
		return false
	}
	if w.lingerSince.IsZero() {
		w.lingerSince = w.now()
	}
	return w.now().Sub(w.lingerSince) < w.passiveGrace
}

func (w *switcher) dropHolderLocked(id string) {
	delete(w.holders, id)
	delete(w.passive, id)
}

// holdersOn is the runs Ben approved that hold the tailnet. An allowlisted
// run on it does not count: hopper switches back from under it once
// passiveGrace is up.
func (w *switcher) holdersOn(name tailnet.Name) int {
	n := 0
	for id, held := range w.holders {
		if held == name && !w.passive[id] {
			n++
		}
	}
	return n
}

// activeWaiters is the runs Ben approved that wait for a tailnet. w.mu is
// held.
func (w *switcher) activeWaiters() int {
	n := 0
	for _, wt := range w.waiters {
		if !wt.passive {
			n++
		}
	}
	return n
}

// clicked is whether Ben clicked for the next switch to the tailnet: he
// confirmed it, or his key released a run waiting for it. w.mu is held.
func (w *switcher) clicked(to tailnet.Name) bool {
	if w.confirmed == to {
		return true
	}
	for _, wt := range w.waiters {
		if wt.released && wt.need == to {
			return true
		}
	}
	return false
}

func (w *switcher) needsClick() bool {
	return w.mode != tailnet.ModeAuto || w.askAgain
}

// nextAway is the tailnet the longest-waiting run needs, if that is not the
// main tailnet.
func (w *switcher) nextAway() tailnet.Name {
	var oldest *waiter
	for _, wt := range w.waiters {
		if wt.need != tailnet.Main && !wt.passive && (oldest == nil || wt.since.Before(oldest.since)) {
			oldest = wt
		}
	}
	if oldest == nil {
		return ""
	}
	return oldest.need
}

func (w *switcher) hostsFor(name tailnet.Name) []string {
	var hosts []string
	for _, wt := range w.waiters {
		if wt.need == name && !wt.passive {
			hosts = append(hosts, wt.hosts...)
		}
	}
	slices.Sort(hosts)
	return slices.Compact(hosts)
}

func (w *switcher) runsFor(name tailnet.Name) ([]string, int) {
	var (
		runs  []string
		steps int
	)
	for id, wt := range w.waiters {
		if wt.need == name && !wt.passive {
			runs = append(runs, id)
			steps += wt.steps
		}
	}
	slices.Sort(runs)
	return runs, steps
}

func (w *switcher) pendingLocked() *PendingSwitch {
	if w.record != nil || (w.current.Tailnet != tailnet.Main && w.switching == "") {
		return nil
	}
	to := cmp.Or(w.switching, w.nextAway())
	if to == "" {
		return nil
	}
	runs, steps := w.runsFor(to)
	drop := 2*w.switchTime + time.Duration(steps)*stepEstimate
	return &PendingSwitch{
		To:          to,
		Runs:        runs,
		DropSeconds: int(drop.Round(5*time.Second) / time.Second),
		NeedsClick:  w.switching == "" && w.needsClick() && !w.clicked(to),
		Switching:   w.switching == to,
	}
}

// reasonLocked says why a run waits for its tailnet.
func (w *switcher) reasonLocked(wt *waiter) string {
	current := w.current.Tailnet
	switch {
	case w.switching == wt.need:
		return fmt.Sprintf("switching to %s", wt.need)
	case wt.need == current && !w.current.Running():
		return fmt.Sprintf("waiting for Tailscale, which is %s", w.current.State)
	case wt.need == current && wt.unresolved != "":
		return fmt.Sprintf("waiting for %s to be ready: %s", wt.need, wt.unresolved)
	case wt.need == current:
		return "starting"
	case wt.need == tailnet.Main && w.record != nil:
		return fmt.Sprintf("waiting for %s: hopper switches back once the runs on %s finish", tailnet.Main, current)
	case wt.need == tailnet.Main:
		return fmt.Sprintf("waiting for %s: you switched to %s, and hopper does not switch you back", tailnet.Main, current)
	case current != tailnet.Main:
		return fmt.Sprintf("waiting for %s: the laptop is on %s, which hopper leaves as you chose", wt.need, current)
	case wt.passive:
		return fmt.Sprintf("waiting for %s: this run started with no card, so it never switches the tailnet; "+
			"it runs once the laptop is on %s", wt.need, wt.need)
	case w.holdersOn(current)+len(w.steady) > 0:
		return fmt.Sprintf("waiting for %s: hopper switches once the runs on %s finish", wt.need, current)
	case w.needsClick() && !w.clicked(wt.need):
		return fmt.Sprintf("waiting for %s: confirm the switch in the page", wt.need)
	default:
		return fmt.Sprintf("waiting for %s", wt.need)
	}
}

func (w *switcher) reason(id string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	if wt, ok := w.waiters[id]; ok {
		return w.reasonLocked(wt)
	}
	return ""
}

func (w *switcher) pendingFor(id string) *PendingSwitch {
	w.mu.Lock()
	defer w.mu.Unlock()
	if p := w.pendingLocked(); p != nil && slices.Contains(p.Runs, id) {
		return p
	}
	return nil
}

func (w *switcher) view() TailnetView {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.viewLocked()
}

func (w *switcher) viewLocked() TailnetView {
	v := TailnetView{
		Current: w.current.Tailnet,
		Home:    tailnet.Main,
		Mode:    w.mode,
		Pending: w.pendingLocked(),
		Error:   cmp.Or(w.readErr, w.switchErr),
	}
	if w.record != nil {
		record := *w.record
		v.Switched = &record
		for _, id := range slices.Sorted(maps.Keys(w.holders)) {
			if w.holders[id] == record.To {
				v.Batch = append(v.Batch, id)
			}
		}
	}
	if v.Error == "" && w.current.State != "" && !w.current.Running() {
		v.Error = "Tailscale is " + w.current.State
	}
	for id, wt := range w.waiters {
		v.Waiting = append(v.Waiting, WaitingRun{RunID: id, Tailnet: wt.need, Reason: w.reasonLocked(wt)})
		if wt.passive && wt.need == tailnet.PCI {
			v.Held += wt.steps
			v.HeldRuns = append(v.HeldRuns, id)
		}
	}
	slices.SortFunc(v.Waiting, func(a, b WaitingRun) int { return cmp.Compare(a.RunID, b.RunID) })
	slices.Sort(v.HeldRuns)
	return v
}

// publish sends the view to the page when it has changed. Publishing is
// serialized, so an older view never lands after a newer one.
func (w *switcher) publish() {
	w.publishing.Lock()
	defer w.publishing.Unlock()
	v := w.view()
	data, err := json.Marshal(v)
	if err != nil {
		slog.Error("encode the tailnet view", "err", err)
		return
	}
	if bytes.Equal(data, w.last) {
		return
	}
	w.last = data
	w.published(v)
}
