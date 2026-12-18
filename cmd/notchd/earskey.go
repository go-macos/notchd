package main

import (
	"fmt"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/hotkey"
	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/notchd/internal/server"
)

// hotkeyHandle is the part of *hotkey.Hotkey the daemon uses; tests replace it.
type hotkeyHandle interface {
	C() <-chan hotkey.Event
	Close() error
	Combo() hotkey.Combo
	Wanted() hotkey.Combo
	Substituted() bool
}

// registerHotkey claims the combination system-wide. The options are chosen by
// the caller; they are a parameter so that a test sees them.
var registerHotkey = func(c hotkey.Combo, o *hotkey.Options) (hotkeyHandle, error) {
	return hotkey.Register(c, o)
}

// claimOptions are desk's: the ladder is the person's, and OnThisKeyboard reads
// the key as the legend printed on this keyboard (a French Mac included), which
// is what a person who wrote "F8" or "N" means, never the ANSI position.
func claimOptions(ladder []hotkey.Modifier) *hotkey.Options {
	return &hotkey.Options{Ladder: ladder, OnThisKeyboard: true}
}

// earsHotkey returns a start-up step that toggles the ears on each press of
// the configured combination, and the means to release it. It records in rep
// what was GRANTED, which is not always what was asked for: `notchd ears
// status` reports it. A combination that cannot be claimed is logged and the
// daemon runs without it: the ears can still be folded with `notchd ears`.
func earsHotkey(cmd *cobra.Command, c fileConfig, rep *server.Shortcut) func(*core.Arbiter) func() {
	return func(a *core.Arbiter) func() {
		w := cmd.ErrOrStderr()
		if c.EarsOff {
			fmt.Fprintln(w, "notchd: ears shortcut off")
			return func() {}
		}
		want := c.Ears.Glyphs()
		h, err := registerHotkey(c.Ears, claimOptions(c.Ladder))
		if err != nil {
			rep.Wanted = want
			fmt.Fprintf(w, "notchd: ears shortcut %s unavailable: %v\n", want, err)
			return func() {}
		}
		rep.Granted = h.Combo().Glyphs()
		if h.Substituted() {
			rep.Wanted = h.Wanted().Glyphs()
			fmt.Fprintf(w, "notchd: ears shortcut %s (asked for %s, it was taken)\n", rep.Granted, rep.Wanted)
		} else {
			fmt.Fprintf(w, "notchd: ears shortcut %s\n", rep.Granted)
		}
		done := make(chan struct{})
		stopped := make(chan struct{})
		go func() {
			defer close(stopped)
			for {
				select {
				case <-done:
					return
				case <-h.C():
					if _, err := a.ToggleEars(); err != nil {
						fmt.Fprintln(w, "notchd: ears:", err)
					}
				}
			}
		}()
		return func() {
			close(done)
			<-stopped
			_ = h.Close()
		}
	}
}
