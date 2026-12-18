package core

import (
	"crypto/rand"
	"encoding/hex"
	"sync"
	"time"
)

// Side is an ear of the notch.
type Side int

// The two ears.
const (
	Left  Side = 1
	Right Side = 2
)

// Peer is who the kernel says is on the other end of the socket.
type Peer struct{ PID, UID int }

// Row is one line of a panel as a Display draws it.
type Row struct {
	Label    string
	Icon     Icon
	Disabled bool
	More     bool // opens a submenu
	Back     bool // returns to the parent level
}

// Panel is the one expanded body. Select is nil for a notification.
type Panel struct {
	Rows      []Row
	Title     string
	Subtitle  string
	Fraction  *float64
	Select    func(row int)
	OwnerName string
}

// Display is what the arbiter drives. The AppKit implementation is in
// internal/display; tests use a recorder.
type Display interface {
	SetEars(left, right *EarSpec) error
	Show(p Panel) error
	Hide() error
	// FoldEars hides both ears, so the collapsed panel is exactly the notch,
	// or shows them again. An expanded panel is not affected.
	FoldEars(folded bool) error
}

// EventKind says which field of an Event is meaningful.
type EventKind int

// The events a session receives.
const (
	EvMenuSelected EventKind = iota + 1
	EvDismissed
	EvEvicted
)

// Reason a panel left without a selection.
type Reason int

// The reasons.
const (
	ReasonTimeout Reason = iota + 1
	ReasonReplaced
	ReasonQueueExpired
)

// Event is one thing that happened to a session.
type Event struct {
	Kind   EventKind
	Path   []string
	Reason Reason
	Side   Side
}

// Timer is the part of time.Timer the arbiter needs.
type Timer interface{ Stop() bool }

// Clock is time as the arbiter sees it, so a test can drive it.
type Clock interface {
	Now() time.Time
	AfterFunc(d time.Duration, f func()) Timer
}

type realClock struct{}

func (realClock) Now() time.Time { return time.Now() }
func (realClock) AfterFunc(d time.Duration, f func()) Timer {
	return time.AfterFunc(d, f)
}

// Config bounds an Arbiter. Zero fields take the defaults.
type Config struct {
	// Priorities maps an app name to its priority; a higher one keeps an ear
	// and jumps the panel queue. A client cannot ask for its own.
	Priorities      map[string]int
	DefaultPriority int
	MaxSessions     int // 16
	MaxPerUID       int // 8
	MaxQueue        int // 32 panels waiting in all
	MaxPerSession   int // 4 panels, shown or waiting, per session
	QueueWait       time.Duration
	RatePerSecond   float64 // per session, 10
	RateBurst       float64 // 20
	Clock           Clock
	Log             func(format string, args ...any)
	// EarsFolded is the state the ears start in (the one saved by the last
	// run); OnFold is told each change, to save it.
	EarsFolded bool
	OnFold     func(folded bool)
}

func (c *Config) defaults() {
	if c.MaxSessions == 0 {
		c.MaxSessions = 16
	}
	if c.MaxPerUID == 0 {
		c.MaxPerUID = 8
	}
	if c.MaxQueue == 0 {
		c.MaxQueue = 32
	}
	if c.MaxPerSession == 0 {
		c.MaxPerSession = 4
	}
	if c.QueueWait == 0 {
		c.QueueWait = 60 * time.Second
	}
	if c.RatePerSecond == 0 {
		c.RatePerSecond = 10
	}
	if c.RateBurst == 0 {
		c.RateBurst = 20
	}
	if c.Clock == nil {
		c.Clock = realClock{}
	}
	if c.Log == nil {
		c.Log = func(string, ...any) {}
	}
	if c.OnFold == nil {
		c.OnFold = func(bool) {}
	}
}

type session struct {
	id       string
	app      string
	prio     int
	peer     Peer
	icon     Icon
	ttl      time.Duration
	ttlTimer Timer
	ears     [3]*EarSpec
	earSeq   [3]uint64
	events   chan Event
	attached bool
	closed   bool
	tokens   float64
	last     time.Time
	panels   int
}

type req struct {
	s        *session
	menu     []MenuItem
	sub      int // index of the open submenu parent, or -1
	title    string
	subtitle string
	fraction *float64
	notify   bool
	dur      time.Duration
	timer    Timer
	expiry   Timer
}

// Arbiter owns the notch on behalf of every session: bounded sessions, one
// expanded panel at a time with a priority queue behind it, one owner per ear
// by priority, and a rate limit per session.
type Arbiter struct {
	cfg      Config
	disp     Display
	mu       sync.Mutex
	sessions map[string]*session
	perUID   map[int]int
	queue    []*req
	cur      *req
	owner    [3]*session
	seq      uint64
	shownEar [3]*EarSpec
	folded   bool
}

// New returns an Arbiter that draws on d. A configured EarsFolded is applied
// at once.
func New(d Display, cfg Config) *Arbiter {
	cfg.defaults()
	a := &Arbiter{cfg: cfg, disp: d, sessions: map[string]*session{}, perUID: map[int]int{}, folded: cfg.EarsFolded}
	if a.folded {
		if err := d.FoldEars(true); err != nil {
			cfg.Log("display: fold ears: %v", err)
		}
	}
	return a
}

// EarsFolded reports whether the ears are folded.
func (a *Arbiter) EarsFolded() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.folded
}

// SetEarsFolded folds or unfolds the ears and reports the state it left them
// in. The request is kept even when the display could not apply it now (the
// screen is gone), as the panel itself keeps it until the screen returns, and
// the error is returned for the caller to show.
func (a *Arbiter) SetEarsFolded(folded bool) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.foldLocked(folded)
}

// ToggleEars flips the state and reports the new one.
func (a *Arbiter) ToggleEars() (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.foldLocked(!a.folded)
}

func (a *Arbiter) foldLocked(folded bool) (bool, error) {
	if folded == a.folded {
		return folded, nil
	}
	a.folded = folded
	a.cfg.OnFold(folded)
	return folded, a.disp.FoldEars(folded)
}

// Sessions reports how many sessions are open.
func (a *Arbiter) Sessions() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.sessions)
}

// Queued reports how many panels wait behind the current one.
func (a *Arbiter) Queued() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.queue)
}

func newID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("notchd: no randomness: " + err.Error()) // crypto/rand does not fail on supported platforms
	}
	return hex.EncodeToString(b[:])
}

// Register opens a session.
func (a *Arbiter) Register(app string, icon Icon, ttl time.Duration, peer Peer) (string, error) {
	if err := ValidateApp(app); err != nil {
		return "", err
	}
	if _, err := ValidateIcon(icon); err != nil {
		return "", err
	}
	if ttl <= 0 {
		ttl = DefaultTTLSec * time.Second
	}
	if ttl > MaxTTLSec*time.Second {
		return "", invalid("ttl longer than %d seconds", MaxTTLSec)
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.sessions) >= a.cfg.MaxSessions {
		return "", ErrExhausted
	}
	if a.perUID[peer.UID] >= a.cfg.MaxPerUID {
		return "", ErrExhausted
	}
	prio, ok := a.cfg.Priorities[app]
	if !ok {
		prio = a.cfg.DefaultPriority
	}
	now := a.cfg.Clock.Now()
	s := &session{id: newID(), app: app, prio: prio, peer: peer, icon: icon, ttl: ttl,
		events: make(chan Event, 16), tokens: a.cfg.RateBurst, last: now}
	a.sessions[s.id] = s
	a.perUID[peer.UID]++
	a.armTTL(s)
	a.cfg.Log("session %s opened by %s pid %d uid %d priority %d", s.id[:8], app, peer.PID, peer.UID, prio)
	return s.id, nil
}

// armTTL (re)starts the idle timer of a session that has no stream.
func (a *Arbiter) armTTL(s *session) {
	if s.ttlTimer != nil {
		s.ttlTimer.Stop()
		s.ttlTimer = nil
	}
	if s.attached {
		return
	}
	s.ttlTimer = a.cfg.Clock.AfterFunc(s.ttl, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if !s.closed { // an attached session never has this timer armed
			a.cfg.Log("session %s expired", s.id[:8])
			a.closeLocked(s)
		}
	})
}

// lookup finds a session and renews its idle timer; limited calls also spend a
// rate token.
func (a *Arbiter) lookup(id string, limited bool) (*session, error) {
	s, ok := a.sessions[id]
	if !ok {
		return nil, ErrNotFound
	}
	a.armTTL(s)
	if limited {
		now := a.cfg.Clock.Now()
		s.tokens += now.Sub(s.last).Seconds() * a.cfg.RatePerSecond
		if s.tokens > a.cfg.RateBurst {
			s.tokens = a.cfg.RateBurst
		}
		s.last = now
		if s.tokens < 1 {
			return nil, ErrRate
		}
		s.tokens--
	}
	return s, nil
}

// Unregister ends a session and removes everything it shows.
func (a *Arbiter) Unregister(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[id]
	if !ok {
		return ErrNotFound
	}
	a.closeLocked(s)
	return nil
}

// Attach opens the session's event stream. The returned channel is closed when
// the session ends. Call Detach when the stream ends: it ends the session,
// which is what makes a crashed client leave nothing behind.
func (a *Arbiter) Attach(id string) (<-chan Event, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, ok := a.sessions[id]
	if !ok {
		return nil, ErrNotFound
	}
	if s.attached {
		return nil, ErrExists
	}
	s.attached = true
	a.armTTL(s) // stops it
	return s.events, nil
}

// Detach is the end of the event stream, hence of the session.
func (a *Arbiter) Detach(id string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if s, ok := a.sessions[id]; ok {
		a.closeLocked(s)
	}
}

func (a *Arbiter) closeLocked(s *session) {
	if s.closed {
		return
	}
	s.closed = true
	if s.ttlTimer != nil {
		s.ttlTimer.Stop()
	}
	delete(a.sessions, s.id)
	a.perUID[s.peer.UID]--
	if a.perUID[s.peer.UID] <= 0 {
		delete(a.perUID, s.peer.UID)
	}
	kept := a.queue[:0]
	for _, r := range a.queue {
		if r.s == s {
			stop(r.expiry)
			continue
		}
		kept = append(kept, r)
	}
	for i := len(kept); i < len(a.queue); i++ {
		a.queue[i] = nil
	}
	a.queue = kept
	s.ears = [3]*EarSpec{}
	a.recomputeEars()
	if a.cur != nil && a.cur.s == s {
		a.finishLocked(a.cur)
	}
	close(s.events)
	a.cfg.Log("session %s closed", s.id[:8])
}

func stop(t Timer) {
	if t != nil {
		t.Stop()
	}
}

func (a *Arbiter) emit(s *session, ev Event) {
	if s.closed {
		return
	}
	select {
	case s.events <- ev:
	default: // a client that does not read its events loses them, not the daemon
	}
}

// SetEar sets or, with an empty spec, clears one ear of a session.
func (a *Arbiter) SetEar(id string, side Side, e EarSpec) error {
	if side != Left && side != Right {
		return invalid("side must be left or right")
	}
	if err := ValidateEar(e); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	s, err := a.lookup(id, true)
	if err != nil {
		return err
	}
	if e.Empty() {
		s.ears[side] = nil
	} else {
		// Updating an ear already held keeps its place in line: a refresh must
		// not lose the ear to an equal-priority session that is waiting.
		if s.ears[side] == nil {
			a.seq++
			s.earSeq[side] = a.seq
		}
		s.ears[side] = &e
	}
	a.recomputeEars()
	return nil
}

// recomputeEars gives each ear to the highest priority session that wants it,
// the earliest request winning a tie, tells a session that lost its slot, and
// redraws only when what is on screen changed.
func (a *Arbiter) recomputeEars() {
	var spec [3]*EarSpec
	for _, side := range []Side{Left, Right} {
		var best *session
		for _, s := range a.sessions {
			if s.ears[side] == nil {
				continue
			}
			if best == nil || s.prio > best.prio || (s.prio == best.prio && s.earSeq[side] < best.earSeq[side]) {
				best = s
			}
		}
		prev := a.owner[side]
		if prev != nil && prev != best && !prev.closed && prev.ears[side] != nil {
			a.emit(prev, Event{Kind: EvEvicted, Side: side})
		}
		a.owner[side] = best
		if best != nil {
			spec[side] = best.ears[side]
		}
	}
	if spec == a.shownEar {
		return
	}
	a.shownEar = spec
	if err := a.disp.SetEars(spec[Left], spec[Right]); err != nil {
		a.cfg.Log("display: set ears: %v", err)
	}
}

// ShowMenu queues a menu and reports its position, 0 being on screen now.
func (a *Arbiter) ShowMenu(id string, items []MenuItem, timeout time.Duration) (int, error) {
	if err := ValidateMenu(items); err != nil {
		return 0, err
	}
	if timeout <= 0 {
		timeout = DefaultMenuSec * time.Second
	}
	if timeout > MaxMenuTimeoutSec*time.Second {
		return 0, invalid("timeout longer than %d seconds", MaxMenuTimeoutSec)
	}
	return a.enqueue(id, &req{menu: items, sub: -1, dur: timeout})
}

// Notify queues a notification.
func (a *Arbiter) Notify(id, text, subtitle string, durationMS uint32, fraction *float64) (int, error) {
	ms, err := ValidateNotify(text, subtitle, durationMS, fraction)
	if err != nil {
		return 0, err
	}
	return a.enqueue(id, &req{notify: true, title: text, subtitle: subtitle, fraction: fraction,
		dur: time.Duration(ms) * time.Millisecond})
}

func (a *Arbiter) enqueue(id string, r *req) (int, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	s, err := a.lookup(id, true)
	if err != nil {
		return 0, err
	}
	if s.panels >= a.cfg.MaxPerSession {
		return 0, ErrExhausted
	}
	r.s = s
	if a.cur == nil {
		s.panels++
		a.showLocked(r)
		return 0, nil
	}
	if len(a.queue) >= a.cfg.MaxQueue {
		return 0, ErrExhausted
	}
	s.panels++
	pos := len(a.queue)
	for i, q := range a.queue { // after every request of equal or higher priority
		if q.s.prio < s.prio {
			pos = i
			break
		}
	}
	a.queue = append(a.queue, nil)
	copy(a.queue[pos+1:], a.queue[pos:])
	a.queue[pos] = r
	r.expiry = a.cfg.Clock.AfterFunc(a.cfg.QueueWait, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		for i, q := range a.queue {
			if q == r {
				a.queue = append(a.queue[:i], a.queue[i+1:]...)
				r.s.panels--
				a.emit(r.s, Event{Kind: EvDismissed, Reason: ReasonQueueExpired})
				return
			}
		}
	})
	return pos + 1, nil
}

func (a *Arbiter) showLocked(r *req) {
	a.cur = r
	stop(r.expiry)
	r.timer = a.cfg.Clock.AfterFunc(r.dur, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.cur == r {
			if !r.notify {
				a.emit(r.s, Event{Kind: EvDismissed, Reason: ReasonTimeout})
			}
			a.finishLocked(r)
		}
	})
	a.drawLocked(r)
}

func (a *Arbiter) drawLocked(r *req) {
	p := Panel{Title: r.title, Subtitle: r.subtitle, Fraction: r.fraction, OwnerName: r.s.app}
	if !r.notify {
		level := r.menu
		if r.sub >= 0 {
			level = r.menu[r.sub].Submenu
			p.Rows = append(p.Rows, Row{Label: "Back", Icon: Icon{Symbol: "chevron.left"}, Back: true})
		}
		for _, it := range level {
			p.Rows = append(p.Rows, Row{Label: it.Label, Icon: it.Icon, Disabled: it.Disabled, More: len(it.Submenu) > 0})
		}
		p.Select = func(row int) { a.selected(r, row) }
	}
	if err := a.disp.Show(p); err != nil {
		a.cfg.Log("display: show: %v", err)
	}
}

// selected handles a click on a row of the current menu.
func (a *Arbiter) selected(r *req, row int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cur != r || r.notify || row < 0 {
		return
	}
	level := r.menu
	if r.sub >= 0 {
		if row == 0 {
			r.sub = -1
			a.drawLocked(r)
			return
		}
		row--
		level = r.menu[r.sub].Submenu
	}
	if row >= len(level) || level[row].Disabled {
		return
	}
	it := level[row]
	if len(it.Submenu) > 0 {
		r.sub = row
		a.drawLocked(r)
		return
	}
	path := []string{it.ID}
	if r.sub >= 0 {
		path = []string{r.menu[r.sub].ID, it.ID}
	}
	a.emit(r.s, Event{Kind: EvMenuSelected, Path: path})
	a.finishLocked(r)
}

// finishLocked takes r off the screen and shows the next waiting panel.
func (a *Arbiter) finishLocked(r *req) {
	if a.cur != r {
		return
	}
	stop(r.timer)
	r.s.panels--
	a.cur = nil
	if len(a.queue) == 0 {
		if err := a.disp.Hide(); err != nil {
			a.cfg.Log("display: hide: %v", err)
		}
		return
	}
	next := a.queue[0]
	a.queue = a.queue[1:]
	a.showLocked(next)
}
