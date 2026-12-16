package core

import (
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"
)

type rig struct {
	t   *testing.T
	clk *fakeClock
	d   *recorder
	a   *Arbiter
	log []string
}

func newRig(t *testing.T, cfg Config) *rig {
	r := &rig{t: t, clk: newClock(), d: &recorder{}}
	cfg.Clock = r.clk
	cfg.Log = func(f string, a ...any) { r.log = append(r.log, fmt.Sprintf(f, a...)) }
	r.a = New(r.d, cfg)
	return r
}

func (r *rig) open(app string) string {
	r.t.Helper()
	id, err := r.a.Register(app, Icon{}, 0, Peer{PID: 1, UID: 501})
	if err != nil {
		r.t.Fatal(err)
	}
	return id
}

func menu(ids ...string) []MenuItem {
	var out []MenuItem
	for _, id := range ids {
		out = append(out, MenuItem{ID: id, Label: "L" + id})
	}
	return out
}

func TestRegisterBounds(t *testing.T) {
	r := newRig(t, Config{MaxSessions: 3, MaxPerUID: 2})
	for _, bad := range []func() error{
		func() error { _, e := r.a.Register("", Icon{}, 0, Peer{}); return e },
		func() error { _, e := r.a.Register("a", Icon{Symbol: "a b"}, 0, Peer{}); return e },
		func() error { _, e := r.a.Register("a", Icon{}, (MaxTTLSec+1)*time.Second, Peer{}); return e },
	} {
		if err := bad(); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
	r.open("a")
	r.open("b")
	if _, err := r.a.Register("c", Icon{}, 0, Peer{UID: 501}); !errors.Is(err, ErrExhausted) {
		t.Fatalf("per-uid: %v", err)
	}
	if _, err := r.a.Register("c", Icon{}, 0, Peer{UID: 7}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.Register("d", Icon{}, 0, Peer{UID: 8}); !errors.Is(err, ErrExhausted) {
		t.Fatalf("sessions: %v", err)
	}
	if r.a.Sessions() != 3 {
		t.Fatal(r.a.Sessions())
	}
}

func TestUnknownSessionAndBadCalls(t *testing.T) {
	r := newRig(t, Config{})
	if err := r.a.SetEar("nope", Left, EarSpec{Text: "x"}); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.a.ShowMenu("nope", menu("a"), 0); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.a.Notify("nope", "x", "", 0, nil); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := r.a.Attach("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	if err := r.a.Unregister("nope"); !errors.Is(err, ErrNotFound) {
		t.Fatal(err)
	}
	r.a.Detach("nope")
	id := r.open("a")
	if err := r.a.SetEar(id, 9, EarSpec{Text: "x"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if err := r.a.SetEar(id, Left, EarSpec{Text: "\x00"}); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := r.a.ShowMenu(id, nil, 0); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := r.a.ShowMenu(id, menu("a"), (MaxMenuTimeoutSec+1)*time.Second); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
	if _, err := r.a.Notify(id, "", "", 0, nil); !errors.Is(err, ErrInvalid) {
		t.Fatal(err)
	}
}

func TestIdleSessionExpiresAndACallRenewsIt(t *testing.T) {
	r := newRig(t, Config{})
	id := r.open("a")
	r.clk.advance(25 * time.Second)
	if err := r.a.SetEar(id, Left, EarSpec{Text: "x"}); err != nil { // renews
		t.Fatal(err)
	}
	r.clk.advance(25 * time.Second)
	if r.a.Sessions() != 1 {
		t.Fatal("a call must renew the idle timer")
	}
	r.clk.advance(10 * time.Second)
	if r.a.Sessions() != 0 || r.d.left != nil {
		t.Fatalf("an idle session must vanish with its ear: sessions=%d left=%v", r.a.Sessions(), r.d.left)
	}
}

func TestAStreamReplacesTheTTLAndItsEndEndsTheSession(t *testing.T) {
	r := newRig(t, Config{})
	id := r.open("a")
	ch, err := r.a.Attach(id)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.Attach(id); !errors.Is(err, ErrExists) {
		t.Fatal(err)
	}
	r.clk.advance(time.Hour)
	if r.a.Sessions() != 1 {
		t.Fatal("an attached session has no idle timeout")
	}
	if _, err := r.a.ShowMenu(id, menu("x"), 0); err != nil {
		t.Fatal(err)
	}
	if err := r.a.SetEar(id, Right, EarSpec{Text: "r"}); err != nil {
		t.Fatal(err)
	}
	// Calls on an attached session must not bring the idle timer back.
	r.clk.advance(time.Hour)
	if r.a.Sessions() != 1 {
		t.Fatal("a call on an attached session re-armed the idle timer")
	}
	r.a.Detach(id) // the client crashed: its connection closed
	if r.a.Sessions() != 0 || r.d.panel != nil || r.d.right != nil {
		t.Fatal("everything the session showed must vanish")
	}
	_ = drain(ch) // the menu timed out during the hour: that event is buffered
	if _, ok := <-ch; ok {
		t.Fatal("the event channel must be closed")
	}
	r.a.Detach(id) // idempotent
}

func TestEarArbitrationByPriority(t *testing.T) {
	r := newRig(t, Config{Priorities: map[string]int{"vip": 5}, DefaultPriority: 1})
	low, low2, vip := r.open("low"), r.open("low2"), r.open("vip")
	lowEv, _ := r.a.Attach(low)
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(r.a.SetEar(low, Left, EarSpec{Text: "low"}))
	must(r.a.SetEar(low2, Left, EarSpec{Text: "low2"}))
	if r.d.left.Text != "low" {
		t.Fatalf("equal priority: the earlier request keeps the slot, got %v", r.d.left)
	}
	must(r.a.SetEar(vip, Left, EarSpec{Text: "vip"}))
	if r.d.left.Text != "vip" {
		t.Fatal("a higher priority takes the slot")
	}
	if got := drain(lowEv); !reflect.DeepEqual(got, []Event{{Kind: EvEvicted, Side: Left}}) {
		t.Fatalf("the loser is told once: %v", got)
	}
	must(r.a.SetEar(vip, Right, EarSpec{Text: "v"}))
	must(r.a.SetEar(vip, Left, EarSpec{})) // clears: low's ear returns
	if r.d.left.Text != "low" || r.d.right.Text != "v" {
		t.Fatalf("left=%v right=%v", r.d.left, r.d.right)
	}
	n := r.d.ears
	must(r.a.SetEar(low2, Right, EarSpec{Text: "ignored"})) // loses to vip, nothing changes on screen
	if r.d.ears != n {
		t.Fatal("redrew without a change")
	}
	must(r.a.Unregister(low))
	if r.d.left.Text != "low2" {
		t.Fatal("the next candidate takes over when the owner leaves")
	}
}

// An owner refreshing its own ear (a badge, a percentage) must keep it against
// an equal-priority session that is waiting: otherwise two such apps would
// evict each other forever.
func TestRefreshingAnEarKeepsIt(t *testing.T) {
	r := newRig(t, Config{DefaultPriority: 1})
	a, b := r.open("a"), r.open("b")
	aEv, _ := r.a.Attach(a)
	for _, c := range []struct {
		id, text string
	}{{a, "a1"}, {b, "b"}, {a, "a2"}} {
		if err := r.a.SetEar(c.id, Left, EarSpec{Text: c.text}); err != nil {
			t.Fatal(err)
		}
	}
	if r.d.left.Text != "a2" {
		t.Fatalf("the owner's refresh lost the ear: %v", r.d.left)
	}
	if got := drain(aEv); len(got) != 0 {
		t.Fatalf("the owner was told it lost the ear: %v", got)
	}
}

func TestPanelQueueIsOneAtATimeAndPrioritised(t *testing.T) {
	r := newRig(t, Config{Priorities: map[string]int{"vip": 5}})
	a, b, vip := r.open("a"), r.open("b"), r.open("vip")
	aEv, _ := r.a.Attach(a)
	pos, _ := r.a.ShowMenu(a, menu("1"), 0)
	if pos != 0 || r.d.title() != "L1" {
		t.Fatalf("first shows at once: %d %q", pos, r.d.title())
	}
	pos, _ = r.a.Notify(b, "from b", "", 1000, nil)
	if pos != 1 {
		t.Fatal(pos)
	}
	pos, _ = r.a.Notify(vip, "from vip", "", 1000, nil)
	if pos != 1 {
		t.Fatalf("a higher priority jumps the queue, got %d", pos)
	}
	pos, _ = r.a.Notify(b, "from b again", "", 1000, nil)
	if pos != 3 {
		t.Fatal(pos)
	}
	if r.a.Queued() != 3 {
		t.Fatal(r.a.Queued())
	}
	r.d.selectRow(0)
	if got := drain(aEv); !reflect.DeepEqual(got, []Event{{Kind: EvMenuSelected, Path: []string{"1"}}}) {
		t.Fatalf("%v", got)
	}
	if r.d.title() != "from vip" {
		t.Fatalf("shows %q", r.d.title())
	}
	r.clk.advance(1000 * time.Millisecond)
	if r.d.title() != "from b" {
		t.Fatalf("shows %q", r.d.title())
	}
	r.clk.advance(time.Second)
	r.clk.advance(time.Second)
	if r.d.panel != nil || r.d.hides == 0 || r.a.Queued() != 0 {
		t.Fatal("the panel folds away when the queue is empty")
	}
}

func TestMenuTimeoutAndQueueExpiry(t *testing.T) {
	r := newRig(t, Config{})
	a, b := r.open("a"), r.open("b")
	aEv, _ := r.a.Attach(a)
	bEv, _ := r.a.Attach(b)
	_, _ = r.a.ShowMenu(a, menu("1"), 10*time.Second)
	_, _ = r.a.ShowMenu(b, menu("2"), 120*time.Second)
	r.clk.advance(10 * time.Second)
	if got := drain(aEv); !reflect.DeepEqual(got, []Event{{Kind: EvDismissed, Reason: ReasonTimeout}}) {
		t.Fatalf("%v", got)
	}
	if r.d.title() != "L2" {
		t.Fatal("the queued menu is promoted")
	}
	// Queue expiry: a waits behind b's long menu longer than QueueWait.
	_, _ = r.a.Notify(a, "late", "", 1000, nil)
	r.clk.advance(61 * time.Second)
	if got := drain(aEv); !reflect.DeepEqual(got, []Event{{Kind: EvDismissed, Reason: ReasonQueueExpired}}) {
		t.Fatalf("%v", got)
	}
	_ = bEv
	// A notification that ends by itself is not "dismissed".
	r.clk.advance(time.Hour)
	_, _ = r.a.Notify(a, "n", "", 100, nil)
	r.clk.advance(time.Second)
	if got := drain(aEv); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestSubmenuNavigationAndSelection(t *testing.T) {
	r := newRig(t, Config{})
	id := r.open("a")
	ev, _ := r.a.Attach(id)
	items := []MenuItem{
		{ID: "go", Label: "Go", Submenu: []MenuItem{{ID: "fast", Label: "Fast"}, {ID: "off", Label: "Off", Disabled: true}}},
		{ID: "x", Label: "X", Disabled: true},
	}
	_, _ = r.a.ShowMenu(id, items, 0)
	if !r.d.panel.Rows[0].More || r.d.panel.Rows[0].Back {
		t.Fatal("row 0 opens a submenu")
	}
	r.d.selectRow(1) // disabled: ignored
	r.d.selectRow(9) // out of range: ignored
	r.d.selectRow(-1)
	r.d.selectRow(0) // open the submenu
	if len(r.d.panel.Rows) != 3 || !r.d.panel.Rows[0].Back {
		t.Fatalf("%v", r.d.panel.Rows)
	}
	r.d.selectRow(2) // disabled child
	r.d.selectRow(7)
	r.d.selectRow(0) // back
	if len(r.d.panel.Rows) != 2 {
		t.Fatal("back returns to the top level")
	}
	r.d.selectRow(0)
	r.d.selectRow(1) // Fast
	if got := drain(ev); !reflect.DeepEqual(got, []Event{{Kind: EvMenuSelected, Path: []string{"go", "fast"}}}) {
		t.Fatalf("%v", got)
	}
	// A late click on a panel that is gone is ignored.
	_, _ = r.a.Notify(id, "n", "", 1000, nil)
	p := *r.d.panel
	if p.Select != nil {
		t.Fatal("a notification has nothing to select")
	}
	(&Arbiter{}).selected(&req{}, 0) // not current: must not touch anything (zero Arbiter would panic on a map)
}

func TestSessionBoundsAndRateLimit(t *testing.T) {
	r := newRig(t, Config{MaxQueue: 4, MaxPerSession: 2, RateBurst: 5, RatePerSecond: 1})
	a, b, c := r.open("a"), r.open("b"), r.open("c")
	_, _ = r.a.Notify(a, "1", "", 1000, nil)
	_, _ = r.a.Notify(a, "2", "", 1000, nil)
	if _, err := r.a.Notify(a, "3", "", 1000, nil); !errors.Is(err, ErrExhausted) {
		t.Fatalf("per session: %v", err)
	}
	_, _ = r.a.Notify(b, "1", "", 1000, nil)
	_, _ = r.a.Notify(b, "2", "", 1000, nil)
	if _, err := r.a.Notify(c, "1", "", 1000, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.Notify(c, "2", "", 1000, nil); !errors.Is(err, ErrExhausted) {
		t.Fatalf("queue: %v", err)
	}
	// Rate: burst 5, then refused until time passes.
	d := r.open("d")
	var refused int
	for i := 0; i < 10; i++ {
		if err := r.a.SetEar(d, Left, EarSpec{Text: fmt.Sprint(i)}); errors.Is(err, ErrRate) {
			refused++
		}
	}
	if refused != 5 {
		t.Fatalf("refused %d of 10, want 5", refused)
	}
	r.clk.advance(2 * time.Second)
	if err := r.a.SetEar(d, Left, EarSpec{Text: "again"}); err != nil {
		t.Fatal(err)
	}
	r.clk.advance(time.Hour) // refill is capped at the burst, not unbounded
	d = r.open("d")          // the idle session above has expired meanwhile
	for i := 0; i < 5; i++ {
		if err := r.a.SetEar(d, Left, EarSpec{Text: "x"}); err != nil {
			t.Fatal(err)
		}
	}
	if err := r.a.SetEar(d, Left, EarSpec{Text: "x"}); !errors.Is(err, ErrRate) {
		t.Fatalf("%v", err)
	}
}

func TestClosingTheCurrentOwnerPromotesAndSlowReadersLoseEvents(t *testing.T) {
	r := newRig(t, Config{DefaultPriority: 0})
	a, b := r.open("a"), r.open("b")
	_, _ = r.a.ShowMenu(a, menu("1"), 0)
	_, _ = r.a.Notify(b, "b", "", 5000, nil)
	_ = r.a.Unregister(a)
	if r.d.title() != "b" {
		t.Fatal("the next panel is promoted when the owner of the current one leaves")
	}
	// Queue entries of a closed session are dropped.
	c := r.open("c")
	_, _ = r.a.Notify(c, "c", "", 5000, nil)
	_ = r.a.Unregister(c)
	if r.a.Queued() != 0 {
		t.Fatal("a closed session leaves no queued panel")
	}
	// A reader that never reads: 16 buffered events, the rest dropped, no block.
	e := r.open("e")
	_, _ = r.a.Attach(e)
	for i := 0; i < 40; i++ {
		r.a.mu.Lock()
		r.a.emit(r.a.sessions[e], Event{Kind: EvDismissed})
		r.a.mu.Unlock()
	}
	r.a.emit(&session{closed: true}, Event{}) // closed: ignored
}

func TestDisplayErrorsAreLoggedNotFatal(t *testing.T) {
	r := newRig(t, Config{})
	r.d.failed = errors.New("no main loop")
	id := r.open("a")
	if err := r.a.SetEar(id, Left, EarSpec{Text: "x"}); err != nil {
		t.Fatal(err)
	}
	_, _ = r.a.Notify(id, "n", "", 10, nil)
	r.clk.advance(time.Second)
	var seen int
	for _, l := range r.log {
		if len(l) > 8 && l[:8] == "display:" {
			seen++
		}
	}
	if seen < 3 {
		t.Fatalf("set ears, show and hide errors must all be logged: %v", r.log)
	}
}

func TestInternalGuardsAreIdempotent(t *testing.T) {
	r := newRig(t, Config{})
	id := r.open("a")
	other := r.open("b")
	_, _ = r.a.ShowMenu(other, menu("m"), 0)
	r.a.mu.Lock()
	s := r.a.sessions[id]
	r.a.closeLocked(s)
	r.a.closeLocked(s) // a second close must change nothing (and not close a channel twice)
	// emit on a closed session delivers nothing.
	ghost := &session{closed: true, events: make(chan Event, 1)}
	r.a.emit(ghost, Event{Kind: EvEvicted})
	if len(ghost.events) != 0 {
		t.Error("emit delivered to a closed session")
	}
	// finishing a request that is not the current one leaves the screen alone.
	r.a.finishLocked(&req{s: ghost})
	showing := r.a.cur != nil
	r.a.mu.Unlock()
	if !showing || r.d.panel == nil {
		t.Fatal("finishing a stale request hid the current panel")
	}
	closed := 0
	for _, l := range r.log {
		if len(l) > 7 && l[len(l)-6:] == "closed" {
			closed++
		}
	}
	if closed != 1 {
		t.Fatalf("closed logged %d times: %v", closed, r.log)
	}
	if r.a.perUID[501] != 1 {
		t.Fatalf("per-uid count %d after a double close", r.a.perUID[501])
	}
}

func TestRealClock(t *testing.T) {
	c := realClock{}
	done := make(chan struct{})
	tm := c.AfterFunc(time.Millisecond, func() { close(done) })
	<-done
	if tm.Stop() || c.Now().IsZero() {
		t.Fatal("real clock")
	}
	a := New(&recorder{}, Config{})
	if a.cfg.MaxSessions != 16 {
		t.Fatal("defaults")
	}
	a.cfg.Log("x") // the default logger discards
}
