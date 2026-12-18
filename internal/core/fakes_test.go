package core

import (
	"bytes"
	"image"
	"image/png"
	"sort"
	"sync"
	"time"
)

// fakeClock is time the test advances by hand.
type fakeClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*fakeTimer
}

type fakeTimer struct {
	c       *fakeClock
	at      time.Time
	f       func()
	stopped bool
	fired   bool
}

func newClock() *fakeClock { return &fakeClock{now: time.Unix(1_000_000, 0)} }

func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }

func (c *fakeClock) AfterFunc(d time.Duration, f func()) Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	t := &fakeTimer{c: c, at: c.now.Add(d), f: f}
	c.timers = append(c.timers, t)
	return t
}

func (t *fakeTimer) Stop() bool {
	t.c.mu.Lock()
	defer t.c.mu.Unlock()
	was := !t.stopped && !t.fired
	t.stopped = true
	return was
}

// advance moves time forward, firing due timers in order, outside the lock.
func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	target := c.now.Add(d)
	c.mu.Unlock()
	for {
		c.mu.Lock()
		var due []*fakeTimer
		for _, t := range c.timers {
			if !t.stopped && !t.fired && !t.at.After(target) {
				due = append(due, t)
			}
		}
		if len(due) == 0 {
			c.now = target
			c.mu.Unlock()
			return
		}
		sort.Slice(due, func(i, j int) bool { return due[i].at.Before(due[j].at) })
		t := due[0]
		t.fired = true
		if t.at.After(c.now) {
			c.now = t.at
		}
		c.mu.Unlock()
		t.f()
	}
}

// recorder is a Display that remembers what it was told.
type recorder struct {
	mu      sync.Mutex
	left    *EarSpec
	right   *EarSpec
	panel   *Panel
	shows   int
	hides   int
	ears    int
	failed  error
	folds   []bool
	foldErr error
}

func (r *recorder) FoldEars(f bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.folds = append(r.folds, f)
	return r.foldErr
}

func (r *recorder) SetEars(l, rt *EarSpec) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.left, r.right = l, rt
	r.ears++
	return r.failed
}

func (r *recorder) Show(p Panel) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.panel = &p
	r.shows++
	return r.failed
}

func (r *recorder) Hide() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.panel = nil
	r.hides++
	return r.failed
}

func (r *recorder) title() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.panel == nil {
		return ""
	}
	if r.panel.Title != "" {
		return r.panel.Title
	}
	return r.panel.Rows[0].Label
}

func (r *recorder) selectRow(i int) {
	r.mu.Lock()
	p := r.panel
	r.mu.Unlock()
	p.Select(i)
}

func pngBytes(w, h int) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewGray(image.Rect(0, 0, w, h))); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func drain(ch <-chan Event) []Event {
	var out []Event
	for {
		select {
		case e, ok := <-ch:
			if !ok {
				return out
			}
			out = append(out, e)
		default:
			return out
		}
	}
}
