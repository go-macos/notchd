package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/go-macos/hotkey"
	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	"github.com/hashicorp/hcl/v2/hclsyntax"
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

// keysOff, as the keys of a shortcut, claims no hot key at all.
const keysOff = "off"

// envConfig names the environment variable that overrides the config path, as
// XRDESK_CONFIG does for desk. Tests set it.
const envConfig = "NOTCHD_CONFIG"

// maxConfigBytes bounds the config and state files before they are parsed.
const maxConfigBytes = 64 << 10

// actionEars is the one shortcut there is: fold and unfold the ears.
const actionEars = "ears"

// userConfigDir is replaceable so tests keep to a temporary directory.
var userConfigDir = os.UserConfigDir

// defaultLadder is desk's DefaultLadder: Control, then Shift, then both. It is
// what is tried, in that order, when the combination is held by another
// application. A rung that adds nothing the combination has is skipped.
func defaultLadder() []hotkey.Modifier {
	return []hotkey.Modifier{hotkey.Control, hotkey.Shift, hotkey.Control | hotkey.Shift}
}

// fileConfig is notchd's config, in HCL, as desk's is:
//
//	shortcut "ears" {
//	  keys = "ctrl+alt+cmd+F8"   # the legend on the key, "off" for none
//	}
//	fallback = ["ctrl", "shift", "ctrl+shift"]   # [] refuses and reports
type fileConfig struct {
	// Ears is the combination asked for; unset when EarsOff.
	Ears    hotkey.Combo
	EarsOff bool
	// Ladder is what is added to Ears, rung by rung, when it is taken. It is
	// never nil: empty means no fallback (hotkey reads nil as ITS default).
	Ladder []hotkey.Modifier
}

// defaultConfig is the config of an absent file.
func defaultConfig() fileConfig {
	// The default is a constant that the tests parse.
	c, _ := hotkey.ParseCombo(DefaultEarsKeys)
	return fileConfig{Ears: c, Ladder: defaultLadder()}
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

// readBounded reads a file of at most maxConfigBytes. A missing file is
// (nil, nil).
func readBounded(path string) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxConfigBytes+1))
	if err != nil {
		return nil, err
	}
	if len(b) > maxConfigBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, maxConfigBytes)
	}
	return b, nil
}

// refuseLegacyConfig stops the daemon when a v0.3.0 JSON config sits in dir
// and the HCL one does not exist: its ears_hotkey (or "off") would otherwise
// be dropped silently and the default combination claimed instead.
func refuseLegacyConfig(dir, conf string) error {
	old := filepath.Join(dir, "config.json")
	if _, err := os.Stat(old); err != nil {
		return nil
	}
	if _, err := os.Stat(conf); err == nil {
		return nil
	}
	return fmt.Errorf("%s is the v0.3.0 JSON config and is no longer read: move its ears_hotkey into %s as shortcut \"ears\" { keys = \"...\" } (or \"off\"), then delete it", old, conf)
}

// loadConfig reads the config file; an absent one is the defaults. Everything
// wrong with it is reported at once, each with file:line:column, so that the
// daemon stops at start with the file's name instead of running without the
// hot key that was asked for.
func loadConfig(path string) (fileConfig, error) {
	b, err := readBounded(path)
	if err != nil {
		return defaultConfig(), err
	}
	// A missing file is a nil source, which parses to the defaults as an
	// empty one does.
	return parseConfig(path, b)
}

// problem is one finding, with where it is.
type problem struct {
	line, col int
	msg       string
}

// problems is the error of a config with findings: one line each.
type problems struct {
	path string
	list []problem
}

func (p *problems) add(r hcl.Range, format string, a ...any) {
	p.list = append(p.list, problem{r.Start.Line, r.Start.Column, fmt.Sprintf(format, a...)})
}

func (p *problems) Error() string {
	sort.SliceStable(p.list, func(i, j int) bool {
		if p.list[i].line != p.list[j].line {
			return p.list[i].line < p.list[j].line
		}
		return p.list[i].col < p.list[j].col
	})
	var sb strings.Builder
	for i, q := range p.list {
		if i > 0 {
			sb.WriteByte('\n')
		}
		fmt.Fprintf(&sb, "%s:%d:%d: %s", p.path, q.line, q.col, q.msg)
	}
	return sb.String()
}

// parseConfig reads the HCL of path. It uses hclsyntax directly, since the
// ranges of each block, label and value are what the findings are pinned to.
func parseConfig(path string, src []byte) (fileConfig, error) {
	c := defaultConfig()
	ps := &problems{path: path}
	file, diags := hclsyntax.ParseConfig(src, path, hcl.InitialPos)
	if diags.HasErrors() {
		for _, d := range diags {
			if d.Severity != hcl.DiagError {
				continue
			}
			r := hcl.Range{Start: hcl.InitialPos}
			if d.Subject != nil {
				r = *d.Subject
			}
			ps.add(r, "%s: %s", d.Summary, d.Detail)
		}
		// A body that did not parse says nothing reliable.
		return c, ps
	}
	body := file.Body.(*hclsyntax.Body)
	for name, a := range body.Attributes {
		if name != "fallback" {
			ps.add(a.NameRange, "unknown setting %q (known: fallback)", name)
			continue
		}
		var rungs []string
		if d := gohcl.DecodeExpression(a.Expr, nil, &rungs); d.HasErrors() {
			ps.add(a.Expr.Range(), `fallback must be a list of modifiers, e.g. ["ctrl", "shift", "ctrl+shift"]`)
			continue
		}
		c.Ladder = make([]hotkey.Modifier, 0, len(rungs))
		for _, r := range rungs {
			m, err := hotkey.ParseModifier(r)
			if err != nil {
				ps.add(a.Expr.Range(), "fallback: %v", err)
				break
			}
			c.Ladder = append(c.Ladder, m)
		}
	}
	seen := map[string]hcl.Range{}
	for _, b := range body.Blocks {
		if b.Type != "shortcut" {
			ps.add(b.TypeRange, "unknown block %q (known: shortcut)", b.Type)
			continue
		}
		if len(b.Labels) != 1 {
			ps.add(b.DefRange(), `a shortcut takes one label, its action: shortcut "ears" { ... }`)
			continue
		}
		action := b.Labels[0]
		if action != actionEars {
			ps.add(b.LabelRanges[0], "unknown action %q (known: %s)", action, actionEars)
			continue
		}
		if prev, dup := seen[action]; dup {
			ps.add(b.LabelRanges[0], "shortcut %q is already set at line %d", action, prev.Start.Line)
			continue
		}
		seen[action] = b.LabelRanges[0]
		for _, nb := range b.Body.Blocks {
			ps.add(nb.TypeRange, "a shortcut holds no block, only keys")
		}
		for name, a := range b.Body.Attributes {
			if name != "keys" {
				ps.add(a.NameRange, "unknown setting %q (known: keys)", name)
			}
		}
		a, ok := b.Body.Attributes["keys"]
		if !ok {
			ps.add(b.DefRange(), "shortcut %q has no keys", action)
			continue
		}
		var keys string
		if d := gohcl.DecodeExpression(a.Expr, nil, &keys); d.HasErrors() {
			ps.add(a.Expr.Range(), `keys must be a string, e.g. "ctrl+alt+cmd+F8"`)
			continue
		}
		if keys == keysOff {
			c.EarsOff = true
			continue
		}
		combo, err := hotkey.ParseCombo(keys)
		if err != nil {
			ps.add(a.Expr.Range(), "keys: %v (keys: %s)", err, hotkey.KeyNames())
			continue
		}
		c.Ears = combo
	}
	if len(ps.list) > 0 {
		return c, ps
	}
	return c, nil
}

// loadState reads the saved state; an absent or unreadable file is the default
// (ears showing), since a state that cannot be read must not stop the daemon.
func loadState(path string) fileState {
	b, err := readBounded(path)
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
