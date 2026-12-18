package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/go-macos/hotkey"
	"github.com/go-macos/hotkey/shortcuts"
	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/notchd/internal/server"
)

func TestClaimOptions(t *testing.T) {
	ladder := []hotkey.Modifier{}
	o := claimOptions(ladder)
	// The key is the legend on this keyboard, never the ANSI position.
	if !o.OnThisKeyboard {
		t.Error("OnThisKeyboard is off")
	}
	// An empty ladder must stay empty and non-nil: nil is hotkey's default.
	if o.Ladder == nil || len(o.Ladder) != 0 {
		t.Errorf("ladder: %v", o.Ladder)
	}
	if o = claimOptions(shortcuts.DefaultLadder()); !equalLadder(o.Ladder, shortcuts.DefaultLadder()) {
		t.Errorf("ladder: %v", o.Ladder)
	}
}

func TestEarsHotkeyStep(t *testing.T) {
	newArbiter := func() (*core.Arbiter, *fakeDisplay) {
		d := &fakeDisplay{}
		return core.New(d, core.Config{}), d
	}
	def := defaultConfig()
	t.Run("off", func(t *testing.T) {
		got := useHotkey(t, nil, errors.New("must not be called"))
		var log bytes.Buffer
		c := RootCmd()
		c.SetErr(&log)
		a, _ := newArbiter()
		rep := &server.Shortcut{}
		off := def
		off.EarsOff = true
		earsHotkey(c, off, rep)(a)()
		if got.opts != nil || *rep != (server.Shortcut{}) || !strings.Contains(log.String(), "off") {
			t.Fatalf("off registered a hot key or reported one: %+v, %q", *rep, log.String())
		}
	})
	t.Run("unavailable", func(t *testing.T) {
		// A handle comes back beside the error: it must not be used.
		h := &fakeHotkey{ch: make(chan hotkey.Event)}
		useHotkey(t, h, errors.New("taken"))
		var log bytes.Buffer
		c := RootCmd()
		c.SetErr(&log)
		a, _ := newArbiter()
		rep := &server.Shortcut{}
		earsHotkey(c, def, rep)(a)()
		if !strings.Contains(log.String(), "unavailable: taken") || strings.Count(log.String(), "\n") != 1 || h.closed {
			t.Fatalf("log: %q, closed %v", log.String(), h.closed)
		}
		// Nothing granted, and what was asked for is said.
		if rep.Granted != "" || rep.Wanted != def.Ears.Glyphs() {
			t.Fatalf("reported %+v", *rep)
		}
	})
	for _, sub := range []bool{false, true} {
		name := "claimed"
		if sub {
			name = "substituted"
		}
		t.Run(name, func(t *testing.T) {
			asked := def.Ears
			granted := asked
			if sub {
				granted.Mods |= hotkey.Shift
			}
			h := &fakeHotkey{ch: make(chan hotkey.Event), combo: granted, wanted: asked, substituted: sub}
			got := useHotkey(t, h, nil)
			var log bytes.Buffer
			c := RootCmd()
			c.SetErr(&log)
			a, d := newArbiter()
			rep := &server.Shortcut{}
			stop := earsHotkey(c, def, rep)(a)
			if got.combo != asked || got.opts == nil || !got.opts.OnThisKeyboard || !equalLadder(got.opts.Ladder, def.Ladder) {
				t.Fatalf("registered %v with %+v", got.combo, got.opts)
			}
			wantRep := server.Shortcut{Granted: granted.Glyphs()}
			if sub {
				wantRep.Wanted = asked.Glyphs()
			}
			if *rep != wantRep {
				t.Fatalf("reported %+v, want %+v", *rep, wantRep)
			}
			if strings.Contains(log.String(), "it was taken") != sub || !strings.Contains(log.String(), granted.Glyphs()) {
				t.Fatalf("log: %q", log.String())
			}
			h.ch <- hotkey.Event{Combo: granted}
			h.ch <- hotkey.Event{Combo: granted}
			h.ch <- hotkey.Event{Combo: granted}
			stop()
			if !h.closed {
				t.Fatal("stop did not close the hot key")
			}
			if f := d.folded(); len(f) != 3 || !f[0] || f[1] || !f[2] {
				t.Fatalf("three presses folded %v, want [true false true]", f)
			}
			if !a.EarsFolded() {
				t.Fatal("ears not folded after three presses")
			}
		})
	}
	t.Run("a failing display is logged", func(t *testing.T) {
		h := &fakeHotkey{ch: make(chan hotkey.Event), combo: def.Ears, wanted: def.Ears}
		useHotkey(t, h, nil)
		var log lockedBuffer
		c := RootCmd()
		c.SetErr(&log)
		d := &fakeDisplay{foldErr: errors.New("boom")}
		a := core.New(d, core.Config{})
		stop := earsHotkey(c, def, &server.Shortcut{})(a)
		h.ch <- hotkey.Event{Combo: def.Ears}
		stop()
		if !strings.Contains(log.String(), "notchd: ears: boom") {
			t.Fatalf("log: %q", log.String())
		}
	})
}
