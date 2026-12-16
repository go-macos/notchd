// Package display draws the arbiter's decisions in the notch through
// go-macos/notch. The content types here are plain values built on notch's
// Builder, so they are tested without AppKit.
package display

import (
	"math"
	"unicode/utf8"

	"github.com/go-macos/notch"
	"github.com/go-macos/notchd/internal/core"
)

// placeholder is drawn for a PNG icon: notch v0.1.0 has no image primitive, so
// PNG bytes are validated by the daemon but cannot be rendered yet.
const placeholder = "app.fill"

// iconName is the SF Symbol drawn for an icon.
func iconName(i core.Icon) string {
	if i.Symbol != "" {
		return i.Symbol
	}
	if len(i.PNG) > 0 {
		return placeholder
	}
	return ""
}

func textWidth(s string) float64 {
	return math.Min(float64(utf8.RuneCountInString(s))*7+8, 360)
}

// Ear is the content of one ear: symbol, text and badge, left to right.
type Ear struct{ Spec core.EarSpec }

// Size implements notch.Content.
func (e Ear) Size() notch.Size {
	w := 6.0
	if iconName(e.Spec.Icon) != "" {
		w += 22
	}
	if e.Spec.Text != "" {
		w += textWidth(e.Spec.Text)
	}
	if e.Spec.Badge != "" {
		w += textWidth(e.Spec.Badge) + 4
	}
	return notch.Size{Width: w, Height: 22}
}

// Build implements notch.Content.
func (e Ear) Build(b notch.Builder) {
	x := 3.0
	if n := iconName(e.Spec.Icon); n != "" {
		b.Symbol(notch.Rect{X: x, Y: 2, Width: 18, Height: 18}, n, "icon")
		x += 22
	}
	if e.Spec.Text != "" {
		w := textWidth(e.Spec.Text)
		b.Text(notch.Rect{X: x, Y: 3, Width: w, Height: 16}, e.Spec.Text, notch.TextStyle{Size: 12})
		x += w
	}
	if e.Spec.Badge != "" {
		b.Text(notch.Rect{X: x + 4, Y: 3, Width: textWidth(e.Spec.Badge), Height: 16}, e.Spec.Badge,
			notch.TextStyle{Size: 11, Bold: true, Secondary: true})
	}
}

const (
	rowHeight = 26
	bodyPad   = 8
)

// Body is the expanded panel: a title, an optional progress bar, and rows.
type Body struct{ P core.Panel }

// Size implements notch.Content.
func (b Body) Size() notch.Size {
	w, h := 200.0, float64(bodyPad)
	grow := func(s string, extra float64) { w = math.Max(w, textWidth(s)+extra+24) }
	if b.P.Title != "" {
		grow(b.P.Title, 0)
		h += 22
	}
	if b.P.Subtitle != "" {
		grow(b.P.Subtitle, 0)
		h += 18
	}
	if b.P.Fraction != nil {
		h += 18
	}
	for _, r := range b.P.Rows {
		grow(r.Label, 48)
		h += rowHeight
	}
	return notch.Size{Width: w, Height: h + bodyPad}
}

// Build implements notch.Content.
func (b Body) Build(bl notch.Builder) {
	sz := b.Size()
	y := float64(bodyPad)
	if b.P.Title != "" {
		bl.Text(notch.Rect{X: 12, Y: y, Width: sz.Width - 24, Height: 18}, b.P.Title, notch.TextStyle{Size: 13, Bold: true})
		y += 22
	}
	if b.P.Subtitle != "" {
		bl.Text(notch.Rect{X: 12, Y: y, Width: sz.Width - 24, Height: 16}, b.P.Subtitle, notch.TextStyle{Size: 11, Secondary: true})
		y += 18
	}
	if b.P.Fraction != nil {
		bl.Progress(notch.Rect{X: 12, Y: y + 2, Width: sz.Width - 24, Height: 10}, *b.P.Fraction)
		y += 18
	}
	for i, r := range b.P.Rows {
		x := 8.0
		if n := iconName(r.Icon); n != "" {
			bl.Symbol(notch.Rect{X: x + 4, Y: y + 4, Width: 18, Height: 18}, n, r.Label)
			x += 26
		}
		title := r.Label
		switch {
		case r.Back:
			title = "‹ " + title
		case r.More:
			title += "  ›"
		}
		var do func()
		if !r.Disabled && b.P.Select != nil {
			idx, sel := i, b.P.Select
			do = func() { sel(idx) }
		}
		bl.Button(notch.Rect{X: x, Y: y, Width: sz.Width - x - 8, Height: rowHeight}, title, do)
		y += rowHeight
	}
}
