package display

import (
	"errors"
	"reflect"
	"testing"

	"github.com/go-macos/notch"
	"github.com/go-macos/notchd/internal/core"
)

// call is one primitive a Content drew.
type call struct {
	Op   string
	R    notch.Rect
	S    string
	F    float64
	Live bool
}

type rec struct{ calls []call }

func (r *rec) Text(rc notch.Rect, s string, _ notch.TextStyle) {
	r.calls = append(r.calls, call{Op: "text", R: rc, S: s})
}
func (r *rec) Symbol(rc notch.Rect, name, _ string) {
	r.calls = append(r.calls, call{Op: "symbol", R: rc, S: name})
}
func (r *rec) Progress(rc notch.Rect, f float64) {
	r.calls = append(r.calls, call{Op: "progress", R: rc, F: f})
}
func (r *rec) Button(rc notch.Rect, title string, do func()) {
	r.calls = append(r.calls, call{Op: "button", R: rc, S: title, Live: do != nil})
}

func build(c notch.Content) []call {
	r := &rec{}
	c.Build(r)
	return r.calls
}

func TestIconName(t *testing.T) {
	cases := []struct {
		in   core.Icon
		want string
	}{
		{core.Icon{Symbol: "star"}, "star"},
		{core.Icon{Symbol: "star", PNG: []byte{1}}, "star"},
		{core.Icon{PNG: []byte{1}}, placeholder},
		{core.Icon{}, ""},
	}
	for _, c := range cases {
		if got := iconName(c.in); got != c.want {
			t.Errorf("iconName(%+v) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestTextWidthIsCapped(t *testing.T) {
	if got := textWidth("abc"); got != 3*7+8 {
		t.Fatalf("textWidth(abc) = %v", got)
	}
	long := make([]rune, 1000)
	for i := range long {
		long[i] = 'x'
	}
	if got := textWidth(string(long)); got != 360 {
		t.Fatalf("capped width = %v", got)
	}
}

func TestEarLayout(t *testing.T) {
	full := Ear{Spec: core.EarSpec{Icon: core.Icon{Symbol: "star"}, Text: "abc", Badge: "9"}}
	calls := build(full)
	want := []call{
		{Op: "symbol", R: notch.Rect{X: 3, Y: 2, Width: 18, Height: 18}, S: "star"},
		{Op: "text", R: notch.Rect{X: 25, Y: 3, Width: 29, Height: 16}, S: "abc"},
		{Op: "text", R: notch.Rect{X: 58, Y: 3, Width: 15, Height: 16}, S: "9"},
	}
	if !reflect.DeepEqual(calls, want) {
		t.Fatalf("calls = %+v\nwant   %+v", calls, want)
	}
	if sz := full.Size(); sz != (notch.Size{Width: 6 + 22 + 29 + 15 + 4, Height: 22}) {
		t.Fatalf("size = %+v", sz)
	}
	empty := Ear{}
	if len(build(empty)) != 0 || empty.Size() != (notch.Size{Width: 6, Height: 22}) {
		t.Fatalf("empty ear: %+v %+v", build(empty), empty.Size())
	}
	textOnly := Ear{Spec: core.EarSpec{Text: "abc"}}
	if got := build(textOnly); len(got) != 1 || got[0].R.X != 3 {
		t.Fatalf("text-only ear: %+v", got)
	}
	png := Ear{Spec: core.EarSpec{Icon: core.Icon{PNG: []byte{1}}}}
	if got := build(png); len(got) != 1 || got[0].S != placeholder {
		t.Fatalf("png ear: %+v", got)
	}
}

func TestBodyLayoutAndSelection(t *testing.T) {
	var chosen []int
	f := 0.25
	b := Body{P: core.Panel{
		Title: "T", Subtitle: "S", Fraction: &f,
		Rows: []core.Row{
			{Label: "plain"},
			{Label: "sub", More: true, Icon: core.Icon{Symbol: "folder"}},
			{Label: "back", Back: true},
			{Label: "off", Disabled: true},
		},
		Select: func(i int) { chosen = append(chosen, i) },
	}}
	sz := b.Size()
	if sz.Height != 8+22+18+18+4*rowHeight+8 {
		t.Fatalf("height = %v", sz.Height)
	}
	calls := build(b)
	var titles []string
	var live []bool
	for _, c := range calls {
		if c.Op == "button" {
			titles = append(titles, c.S)
			live = append(live, c.Live)
		}
	}
	if !reflect.DeepEqual(titles, []string{"plain", "sub  ›", "‹ back", "off"}) {
		t.Fatalf("titles = %q", titles)
	}
	if !reflect.DeepEqual(live, []bool{true, true, true, false}) {
		t.Fatalf("live = %v", live)
	}
	if calls[0].S != "T" || calls[1].S != "S" || calls[2].Op != "progress" || calls[2].F != 0.25 {
		t.Fatalf("header = %+v", calls[:3])
	}
	// The icon row shifts its button right of the symbol.
	var sym, btn call
	for _, c := range calls {
		if c.Op == "symbol" {
			sym = c
		}
		if c.Op == "button" && c.S == "sub  ›" {
			btn = c
		}
	}
	if sym.S != "folder" || btn.R.X != 34 {
		t.Fatalf("icon row: %+v %+v", sym, btn)
	}
	rec := &rec{}
	b.Build(rec)
	if sz.Width < 200 {
		t.Fatalf("width = %v", sz.Width)
	}
}

func TestBodyRowsCallSelectWithTheirIndex(t *testing.T) {
	var chosen []int
	b := Body{P: core.Panel{Rows: []core.Row{{Label: "a"}, {Label: "b"}}, Select: func(i int) { chosen = append(chosen, i) }}}
	var dos []func()
	b.Build(btnCapture{&dos})
	for _, d := range dos {
		d()
	}
	if !reflect.DeepEqual(chosen, []int{0, 1}) {
		t.Fatalf("chosen = %v", chosen)
	}
	// A notification has no Select: its rows would be dead.
	dos = nil
	Body{P: core.Panel{Rows: []core.Row{{Label: "a"}}}}.Build(btnCapture{&dos})
	if len(dos) != 1 || dos[0] != nil {
		t.Fatalf("a notification row is live: %v", dos)
	}
}

type btnCapture struct{ dos *[]func() }

func (btnCapture) Text(notch.Rect, string, notch.TextStyle) {}
func (btnCapture) Symbol(notch.Rect, string, string)        {}
func (btnCapture) Progress(notch.Rect, float64)             {}
func (b btnCapture) Button(_ notch.Rect, _ string, do func()) {
	*b.dos = append(*b.dos, do)
}

func TestBodyWidthGrowsWithItsRows(t *testing.T) {
	narrow := Body{P: core.Panel{Rows: []core.Row{{Label: "a"}}}}.Size().Width
	wide := Body{P: core.Panel{Rows: []core.Row{{Label: "a long label that needs room"}}}}.Size().Width
	if narrow != 200 || wide <= narrow {
		t.Fatalf("widths %v %v", narrow, wide)
	}
	titled := Body{P: core.Panel{Title: "a title that is long enough to widen the panel", Subtitle: "and a subtitle that is even longer than the title above it"}}
	if titled.Size().Width <= 200 {
		t.Fatalf("title width = %v", titled.Size().Width)
	}
}

type fakePanel struct {
	ears               [2]notch.Content
	body               notch.Content
	expanded, closed   bool
	earsErr, bodyErr   error
	expandErr, hideErr error
	closeErr           error
	folded             bool
	foldErr            error
}

func (f *fakePanel) SetEars(l, r notch.Content) error {
	f.ears = [2]notch.Content{l, r}
	return f.earsErr
}
func (f *fakePanel) SetBody(c notch.Content) error { f.body = c; return f.bodyErr }
func (f *fakePanel) Expand() error                 { f.expanded = true; return f.expandErr }
func (f *fakePanel) Collapse() error               { f.expanded = false; return f.hideErr }
func (f *fakePanel) Close() error                  { f.closed = true; return f.closeErr }
func (f *fakePanel) SetEarsFolded(b bool) error    { f.folded = b; return f.foldErr }

func TestNotchForwardsToThePanel(t *testing.T) {
	fp := &fakePanel{}
	n := &Notch{p: fp}
	if err := n.SetEars(&core.EarSpec{Text: "L"}, &core.EarSpec{}); err != nil {
		t.Fatal(err)
	}
	if e, ok := fp.ears[0].(Ear); !ok || e.Spec.Text != "L" {
		t.Fatalf("left = %#v", fp.ears[0])
	}
	if fp.ears[1] != nil {
		t.Fatalf("an empty spec must clear the ear, got %#v", fp.ears[1])
	}
	if err := n.SetEars(nil, nil); err != nil || fp.ears[0] != nil {
		t.Fatalf("nil specs: %v %#v", err, fp.ears[0])
	}

	if err := n.Show(core.Panel{Title: "p"}); err != nil {
		t.Fatal(err)
	}
	if b, ok := fp.body.(Body); !ok || b.P.Title != "p" || !fp.expanded {
		t.Fatalf("show: %#v expanded=%v", fp.body, fp.expanded)
	}
	if err := n.Hide(); err != nil || fp.expanded {
		t.Fatalf("hide: %v expanded=%v", err, fp.expanded)
	}
	if err := n.Close(); err != nil || !fp.closed {
		t.Fatalf("close: %v", err)
	}
}

func TestOpen(t *testing.T) {
	old := newPanel
	defer func() { newPanel = old }()
	boom := errors.New("no screen")
	var got notch.Options
	newPanel = func(o notch.Options) (panel, error) { got = o; return nil, boom }
	if n, err := Open(); !errors.Is(err, boom) || n != nil {
		t.Fatalf("Open = %v, %v", n, err)
	}
	if !got.Virtual {
		t.Fatal("the panel must be virtual so external screens work")
	}
	fp := &fakePanel{}
	newPanel = func(notch.Options) (panel, error) { return fp, nil }
	n, err := Open()
	if err != nil || n == nil || n.p != fp {
		t.Fatalf("Open = %v, %v", n, err)
	}
}

func TestNotchFoldsTheEars(t *testing.T) {
	fp := &fakePanel{}
	n := &Notch{p: fp}
	if err := n.FoldEars(true); err != nil || !fp.folded {
		t.Fatalf("FoldEars(true) = %v, folded=%v", err, fp.folded)
	}
	if err := n.FoldEars(false); err != nil || fp.folded {
		t.Fatalf("FoldEars(false) = %v, folded=%v", err, fp.folded)
	}
	boom := errors.New("boom")
	fp.foldErr = boom
	if err := n.FoldEars(true); !errors.Is(err, boom) {
		t.Fatalf("FoldEars: %v", err)
	}
}

func TestNotchReportsPanelErrors(t *testing.T) {
	boom := errors.New("boom")
	fp := &fakePanel{earsErr: boom, bodyErr: boom, hideErr: boom, closeErr: boom}
	n := &Notch{p: fp}
	if err := n.SetEars(nil, nil); !errors.Is(err, boom) {
		t.Fatalf("SetEars: %v", err)
	}
	if err := n.Show(core.Panel{}); !errors.Is(err, boom) || fp.expanded {
		t.Fatalf("Show must not expand after a SetBody failure: %v expanded=%v", err, fp.expanded)
	}
	if err := n.Hide(); !errors.Is(err, boom) {
		t.Fatalf("Hide: %v", err)
	}
	if err := n.Close(); !errors.Is(err, boom) {
		t.Fatalf("Close: %v", err)
	}
	fp = &fakePanel{expandErr: boom}
	if err := (&Notch{p: fp}).Show(core.Panel{}); !errors.Is(err, boom) {
		t.Fatalf("Show after Expand failure: %v", err)
	}
}
