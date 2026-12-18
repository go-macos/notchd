package main

import (
	"fmt"
	"io"

	"github.com/go-macos/notchd/internal/core"
)

// traceDisplay logs every call the arbiter makes on the display, one line each,
// so a live test (and an operator) can see what the notch is told to show.
type traceDisplay struct {
	core.Display
	w io.Writer
}

func earText(e *core.EarSpec) string {
	if e == nil {
		return ""
	}
	return e.Text
}

func (t traceDisplay) SetEars(l, r *core.EarSpec) error {
	fmt.Fprintf(t.w, "trace: ears L=%q R=%q\n", earText(l), earText(r))
	return t.Display.SetEars(l, r)
}

func (t traceDisplay) Show(p core.Panel) error {
	fmt.Fprintf(t.w, "trace: show %q rows=%d\n", p.Title, len(p.Rows))
	return t.Display.Show(p)
}

func (t traceDisplay) FoldEars(folded bool) error {
	fmt.Fprintf(t.w, "trace: fold ears %v\n", folded)
	return t.Display.FoldEars(folded)
}

func (t traceDisplay) Hide() error {
	fmt.Fprintln(t.w, "trace: hide")
	return t.Display.Hide()
}
