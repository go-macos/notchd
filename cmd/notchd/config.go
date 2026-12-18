package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/go-macos/hotkey"
	"github.com/go-macos/hotkey/shortcuts"
)

// DefaultEarsKeys is the combination that folds and unfolds the ears when the
// config does not name another.
//
// It carries the go-xrkit/desk prefix, ⌃⌥⌘, but NOT a letter: desk measured
// ⌃⌥⌘A as granted and never delivered, because an application's menu key
// swallowed it, and a letter is the likeliest thing for a menu to want. F8 is
// held by no desk shortcut (hotkey.DefaultShortcuts lists ⌃F8 alone, a
// different combination) and by no system shortcut.
//
// It is ONE toggle, which desk would refuse for a blind key, because a person
// presses a toggle without knowing what it will do. Here the state is on the
// screen: the ears are either there or they are not, so the press that
// follows a look is never a guess.
const DefaultEarsKeys = "ctrl+alt+cmd+F8"

// envConfig names the environment variable that overrides the config path, as
// XRDESK_CONFIG does for desk. Tests set it.
const envConfig = "NOTCHD_CONFIG"

// maxConfigBytes bounds the config and state files before they are parsed.
const maxConfigBytes = shortcuts.MaxConfigBytes

// actionEars is the one shortcut there is: fold and unfold the ears.
const actionEars = "ears"

// userConfigDir is replaceable so tests keep to a temporary directory.
var userConfigDir = os.UserConfigDir

// fileConfig is notchd's config, in HCL, as desk's is:
//
//	shortcut "ears" {
//	  keys = "ctrl+alt+cmd+F8"   # the legend on the key, "off" for none
//	}
//	fallback = ["ctrl", "shift", "ctrl+shift"]   # [] refuses and reports
//
// The file is read by go-macos/hotkey/shortcuts, which desk shares.
type fileConfig struct {
	// Ears is the combination asked for; unset when EarsOff.
	Ears    hotkey.Combo
	EarsOff bool
	// Ladder is what is added to Ears, rung by rung, when it is taken. It is
	// never nil: empty means no fallback (hotkey reads nil as ITS default).
	Ladder []hotkey.Modifier
}

// defaultEars is DefaultEarsKeys, parsed. The default is a constant that the
// tests parse.
func defaultEars() hotkey.Combo {
	c, _ := hotkey.ParseCombo(DefaultEarsKeys)
	return c
}

// defaultConfig is the config of an absent file.
func defaultConfig() fileConfig {
	return fileConfig{Ears: defaultEars(), Ladder: shortcuts.DefaultLadder()}
}

// configSpec is what the file may say: one action, which may be "off".
func configSpec() shortcuts.Spec {
	return shortcuts.Spec{
		Actions:  []string{actionEars},
		AllowOff: true,
		Wanted:   []hotkey.Combo{defaultEars()},
	}
}

// configPath is $NOTCHD_CONFIG, else <user config dir>/go-macos/notchd.hcl.
func configPath() (string, error) {
	if p := os.Getenv(envConfig); p != "" {
		return p, nil
	}
	dir, err := userConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "go-macos", "notchd.hcl"), nil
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

// refuseLegacyConfig stops the daemon when a v0.3.0 JSON config sits in dir
// and the HCL one does not exist: its ears_hotkey (or "off") would otherwise
// be dropped silently and the default combination claimed instead. A file that
// cannot be examined (a permission error) also stops it: it is not "absent".
func refuseLegacyConfig(dir, conf string) error {
	old := filepath.Join(dir, "config.json")
	oldThere, err := shortcuts.Exists(old)
	if err != nil {
		return err
	}
	if !oldThere {
		return nil
	}
	confThere, err := shortcuts.Exists(conf)
	if err != nil {
		return err
	}
	if confThere {
		return nil
	}
	return fmt.Errorf("%s is the v0.3.0 JSON config and is no longer read: move its ears_hotkey into %s as shortcut \"ears\" { keys = \"...\" } (or \"off\"), then delete it", old, conf)
}

// loadConfig reads the config file; an absent one is the defaults. Everything
// wrong with it is reported at once, each with file:line:column, so that the
// daemon stops at start with the file's name instead of running without the
// hot key that was asked for.
func loadConfig(path string) (fileConfig, error) {
	b, err := shortcuts.ReadBounded(path, maxConfigBytes)
	if err != nil {
		return defaultConfig(), err
	}
	// A missing file is a nil source, which parses to the defaults as an
	// empty one does.
	return parseConfig(path, b)
}

// parseConfig reads the HCL of path.
func parseConfig(path string, src []byte) (fileConfig, error) {
	c := defaultConfig()
	sc, err := shortcuts.Parse(path, src, configSpec())
	if err != nil {
		return c, err
	}
	c.Ladder = sc.Rungs()
	for _, e := range sc.Shortcuts {
		if e.Action != actionEars {
			continue
		}
		if e.Off {
			c.EarsOff = true
			continue
		}
		c.Ears = e.Keys
	}
	return c, nil
}

// loadState reads the saved state; an absent or unreadable file is the default
// (ears showing), since a state that cannot be read must not stop the daemon.
func loadState(path string) fileState {
	b, err := shortcuts.ReadBounded(path, maxConfigBytes)
	var s fileState
	if err != nil || json.Unmarshal(b, &s) != nil {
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
	// A struct of one bool always marshals.
	b, _ := json.Marshal(s)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	err := os.Rename(tmp, path)
	if err != nil {
		_ = os.Remove(tmp)
	}
	return err
}
