package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/hotkey"
	"github.com/go-macos/notchd/internal/core"
)

// DefaultEarsHotkey is the combination that folds and unfolds the ears when
// the config does not name another. ⌃⌥⌘N is held by no macOS system shortcut
// (hotkey.DefaultShortcuts lists none on N), and a clash with another
// application is reported at start-up rather than silently lost.
const DefaultEarsHotkey = "ctrl+alt+cmd+N"

// hotkeyOff, as the ears_hotkey, registers no hot key at all.
const hotkeyOff = "off"

// maxConfigBytes bounds the config and state files before they are parsed.
const maxConfigBytes = 64 << 10

// userConfigDir is replaceable so tests keep to a temporary directory.
var userConfigDir = os.UserConfigDir

// fileConfig is notchd's config file, <user config dir>/notchd/config.json:
//
//	{"ears_hotkey": "ctrl+alt+cmd+N"}
//
// ears_hotkey is read by hotkey.ParseCombo ("ctrl+alt+cmd+N", "⌃⌥⌘N", ...) or
// is "off" for no hot key. Unknown keys are refused, so a typo is not silently
// ignored.
type fileConfig struct {
	EarsHotkey string `json:"ears_hotkey"`
}

// fileState is what survives a restart, <user config dir>/notchd/state.json.
type fileState struct {
	EarsFolded bool `json:"ears_folded"`
}

// stateDir is <user config dir>/notchd.
func stateDir() (string, error) {
	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "notchd"), nil
}

// readJSON reads a bounded file into v. A missing file leaves v alone and is
// not an error; strict refuses unknown keys.
func readJSON(path string, v any, strict bool) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return err
	}
	if len(b) > maxConfigBytes {
		return fmt.Errorf("%s is larger than %d bytes", path, maxConfigBytes)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	if strict {
		dec.DisallowUnknownFields()
	}
	if err := dec.Decode(v); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}

// loadConfig reads the config file; an absent one is the defaults. The hot key
// is checked now, so that a combination that cannot be read stops the daemon
// at start with the file's name instead of leaving it without a hot key.
func loadConfig(path string) (fileConfig, error) {
	c := fileConfig{EarsHotkey: DefaultEarsHotkey}
	if err := readJSON(path, &c, true); err != nil {
		return c, err
	}
	if c.EarsHotkey != hotkeyOff {
		if _, err := hotkey.ParseCombo(c.EarsHotkey); err != nil {
			return c, fmt.Errorf("%s: ears_hotkey: %w (keys: %s)", path, err, hotkey.KeyNames())
		}
	}
	return c, nil
}

// loadState reads the saved state; an absent or unreadable file is the default
// (ears showing), since a state that cannot be read must not stop the daemon.
func loadState(path string) fileState {
	var s fileState
	if err := readJSON(path, &s, false); err != nil {
		return fileState{}
	}
	return s
}

// saveState writes the state through a temporary file and a rename, so a crash
// leaves the previous state and never half of one.
func saveState(path string, s fileState) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".state-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// hotkeyHandle is the part of *hotkey.Hotkey the daemon uses; tests replace it.
type hotkeyHandle interface {
	C() <-chan hotkey.Event
	Close() error
	Combo() hotkey.Combo
	Substituted() bool
}

// registerHotkey claims the combination system-wide. OnThisKeyboard reads the
// key as the legend printed on it, which is what a person who wrote "N" means.
var registerHotkey = func(c hotkey.Combo) (hotkeyHandle, error) {
	return hotkey.Register(c, &hotkey.Options{OnThisKeyboard: true})
}

// earsHotkey returns a start-up step that toggles the ears on each press of
// the configured combination, and the means to release it. A combination that
// cannot be claimed is logged and the daemon runs without it: the ears can
// still be folded with `notchd ears`.
func earsHotkey(cmd *cobra.Command, spec string) func(*core.Arbiter) func() {
	return func(a *core.Arbiter) func() {
		if spec == hotkeyOff {
			return func() {}
		}
		w := cmd.ErrOrStderr()
		combo, err := hotkey.ParseCombo(spec)
		if err != nil {
			fmt.Fprintln(w, "notchd: ears hot key:", err)
			return func() {}
		}
		h, err := registerHotkey(combo)
		if err != nil {
			fmt.Fprintf(w, "notchd: ears hot key %s unavailable: %v\n", combo.Glyphs(), err)
			return func() {}
		}
		if h.Substituted() {
			fmt.Fprintf(w, "notchd: ears hot key %s was taken; using %s\n", combo.Glyphs(), h.Combo().Glyphs())
		} else {
			fmt.Fprintf(w, "notchd: ears hot key %s\n", h.Combo().Glyphs())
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
