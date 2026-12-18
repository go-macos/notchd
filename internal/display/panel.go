package display

import (
	"sync"

	"github.com/go-macos/notch"
	"github.com/go-macos/notchd/internal/core"
)

// panel is the part of *notch.Panel the display drives; tests substitute it.
type panel interface {
	SetEars(left, right notch.Content) error
	SetBody(c notch.Content) error
	Expand() error
	Collapse() error
	SetEarsFolded(folded bool) error
	Close() error
}

// Notch drives one notch panel as a core.Display.
type Notch struct {
	mu sync.Mutex
	p  panel
}

var _ core.Display = (*Notch)(nil)

// newPanel is the seam over AppKit.
var newPanel = func(o notch.Options) (panel, error) { return notch.New(o) }

// Open creates the panel. A screen without a notch gets a virtual one, so the
// daemon also works on an external display.
func Open() (*Notch, error) {
	p, err := newPanel(notch.Options{Virtual: true})
	if err != nil {
		return nil, err
	}
	return &Notch{p: p}, nil
}

func ear(e *core.EarSpec) notch.Content {
	if e == nil || e.Empty() {
		return nil
	}
	return Ear{Spec: *e}
}

// SetEars implements core.Display.
func (n *Notch) SetEars(l, r *core.EarSpec) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.p.SetEars(ear(l), ear(r))
}

// Show implements core.Display.
func (n *Notch) Show(p core.Panel) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	if err := n.p.SetBody(Body{P: p}); err != nil {
		return err
	}
	return n.p.Expand()
}

// Hide implements core.Display.
func (n *Notch) Hide() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.p.Collapse()
}

// FoldEars implements core.Display.
func (n *Notch) FoldEars(folded bool) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.p.SetEarsFolded(folded)
}

// Close removes the panel.
func (n *Notch) Close() error {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.p.Close()
}
