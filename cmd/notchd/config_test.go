package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/go-macos/hotkey"
	"github.com/go-macos/notchd/internal/core"
)

func equalLadder(a, b []hotkey.Modifier) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestDefaultConfig(t *testing.T) {
	c := defaultConfig()
	want, err := hotkey.ParseCombo(DefaultEarsKeys)
	if err != nil {
		t.Fatal(err)
	}
	if c.Ears != want || c.EarsOff {
		t.Fatalf("default: %+v", c)
	}
	// desk's DefaultLadder: Control, Shift, Control|Shift.
	if !equalLadder(c.Ladder, []hotkey.Modifier{hotkey.Control, hotkey.Shift, hotkey.Control | hotkey.Shift}) {
		t.Fatalf("ladder: %v", c.Ladder)
	}
	// The ⌃⌥⌘ prefix of desk, and a key that is not a letter: a letter is
	// what an application's menu swallows.
	if want.Mods != hotkey.Control|hotkey.Option|hotkey.Command {
		t.Fatalf("prefix: %v", want.Mods)
	}
	if k := want.Key.String(); len(k) == 1 {
		t.Fatalf("the default key %q is a character: a menu key could swallow it", k)
	}
	// Not a system shortcut (F8 is also absent from desk's DefaultShortcuts,
	// checked by hand against go-xrkit/desk).
	if sys, err := hotkey.LoadSystemShortcuts(); err == nil {
		if why, taken := sys.Reserved(want); taken {
			t.Fatalf("%s is a system shortcut: %s", want.Glyphs(), why)
		}
	}
}

func TestRefuseLegacyConfig(t *testing.T) {
	dir := t.TempDir()
	conf := filepath.Join(dir, "new.hcl")
	if err := refuseLegacyConfig(dir, conf); err != nil {
		t.Fatalf("no legacy file: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"ears_hotkey":"off"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	err := refuseLegacyConfig(dir, conf)
	if err == nil || !strings.Contains(err.Error(), "config.json") || !strings.Contains(err.Error(), conf) {
		t.Fatalf("legacy file alone: %v", err)
	}
	if err := os.WriteFile(conf, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := refuseLegacyConfig(dir, conf); err != nil {
		t.Fatalf("both files: %v", err)
	}
}

// A Stat that fails for any reason but "not there" must stop the daemon, not
// let an old config pass for an absent one.
func TestRefuseLegacyConfigStatError(t *testing.T) {
	if os.Geteuid() == 0 || runtime.GOOS == "windows" {
		t.Skip("permission bits do not bind here")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(dir, 0o700) }()
	if err := refuseLegacyConfig(dir, filepath.Join(dir, "new.hcl")); err == nil || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unreadable directory: %v", err)
	}

	// The legacy file is there and readable; the HCL one cannot be examined.
	legacy := t.TempDir()
	if err := os.WriteFile(filepath.Join(legacy, "config.json"), []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	locked := t.TempDir()
	if err := os.Chmod(locked, 0); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.Chmod(locked, 0o700) }()
	if err := refuseLegacyConfig(legacy, filepath.Join(locked, "notchd.hcl")); err == nil || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("unreadable HCL directory: %v", err)
	}
}

func TestConfigPath(t *testing.T) {
	t.Setenv(envConfig, "/x/y.hcl")
	if p, err := configPath(); err != nil || p != "/x/y.hcl" {
		t.Fatalf("env: %q, %v", p, err)
	}
	t.Setenv(envConfig, "")
	old := userConfigDir
	defer func() { userConfigDir = old }()
	userConfigDir = func() (string, error) { return "/cfg", nil }
	if p, err := configPath(); err != nil || p != filepath.Join("/cfg", "go-macos", "notchd.hcl") {
		t.Fatalf("default: %q, %v", p, err)
	}
	userConfigDir = func() (string, error) { return "", errors.New("no") }
	if _, err := configPath(); err == nil {
		t.Fatal("no config dir: no error")
	}
}

// The state directory is resolved before the config path; when only the
// second lookup fails, the daemon must still refuse to start.
func TestRunDaemonNeedsTheConfigPath(t *testing.T) {
	t.Setenv(envConfig, "")
	old := userConfigDir
	defer func() { userConfigDir = old }()
	oldStart := runStart
	defer func() { runStart = oldStart }()
	errReached := errors.New("the display loop was reached")
	runStart = func(func(core.Display) error) error { return errReached }
	for _, failAt := range []int{1, 2} {
		calls := 0
		userConfigDir = func() (string, error) {
			calls++
			if calls == failAt {
				return "", errors.New("no config dir")
			}
			return t.TempDir(), nil
		}
		err := runDaemon(RootCmd(), "", "", "", false)
		if err == nil || errors.Is(err, errReached) || calls != failAt {
			t.Fatalf("fail at %d: err = %v after %d lookups", failAt, err, calls)
		}
	}
}

func TestRunDaemonRefusesTheLegacyConfig(t *testing.T) {
	t.Setenv(envConfig, "")
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "notchd"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notchd", "config.json"), []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	old, oldStart := userConfigDir, runStart
	defer func() { userConfigDir, runStart = old, oldStart }()
	userConfigDir = func() (string, error) { return root, nil }
	reached := false
	runStart = func(func(core.Display) error) error { reached = true; return nil }
	err := runDaemon(RootCmd(), "", "", "", false)
	if err == nil || reached || !strings.Contains(err.Error(), "config.json") {
		t.Fatalf("err = %v, display reached = %v", err, reached)
	}
}

// A missing file is the defaults and an empty one parses to the same.
func TestLoadConfigMissingIsTheDefaults(t *testing.T) {
	c, err := loadConfig(filepath.Join(t.TempDir(), "absent.hcl"))
	if err != nil || c.EarsOff || c.Ears.String() != defaultConfig().Ears.String() {
		t.Fatalf("%+v, %v", c, err)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "c.hcl")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	def := defaultConfig()
	c, err := loadConfig(filepath.Join(dir, "absent.hcl"))
	if err != nil || c.Ears != def.Ears || !equalLadder(c.Ladder, def.Ladder) {
		t.Fatalf("absent: %+v, %v", c, err)
	}
	if c, err = loadConfig(write("")); err != nil || c.Ears != def.Ears {
		t.Fatalf("empty file: %+v, %v", c, err)
	}
	e, _ := hotkey.ParseCombo("⌥⌘E")
	if c, err = loadConfig(write("shortcut \"ears\" {\n  keys = \"⌥⌘E\"\n}\n")); err != nil || c.Ears != e || c.EarsOff {
		t.Fatalf("custom: %+v, %v", c, err)
	}
	if c, err = loadConfig(write("shortcut \"ears\" {\n  keys = \"off\"\n}\n")); err != nil || !c.EarsOff {
		t.Fatalf("off: %+v, %v", c, err)
	}
	// The fallback ladder is the person's. [] is NOT the default: it is no
	// fallback, and it must reach hotkey as an empty, non-nil list.
	for body, want := range map[string][]hotkey.Modifier{
		`fallback = []`:                       {},
		`fallback = ["shift"]`:                {hotkey.Shift},
		`fallback = ["ctrl+shift", "option"]`: {hotkey.Control | hotkey.Shift, hotkey.Option},
	} {
		c, err := loadConfig(write(body))
		if err != nil || c.Ladder == nil || !equalLadder(c.Ladder, want) {
			t.Errorf("%s: %v, %v", body, c.Ladder, err)
		}
	}
	// The limit is on the size of the file: a valid file of exactly the limit
	// is read, one byte more is refused before it is parsed.
	pad := func(n int) string {
		const doc = "fallback = []"
		return doc + strings.Repeat(" ", n-len(doc))
	}
	if c, err := loadConfig(write(pad(maxConfigBytes))); err != nil || len(c.Ladder) != 0 {
		t.Errorf("a file of exactly the limit: %+v, %v", c, err)
	}
	if _, err := loadConfig(write(pad(maxConfigBytes + 1))); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a file over the limit: %v", err)
	}
	if _, err := loadConfig(dir); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("a directory as the config: %v", err)
	}
	if os.Geteuid() != 0 {
		p := filepath.Join(t.TempDir(), "locked.hcl")
		if err := os.WriteFile(p, nil, 0); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(p); err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("an unreadable config: %v", err)
		}
	}
}

// Every finding names file:line:column, and all of them come at once.
func TestConfigFindings(t *testing.T) {
	for name, c := range map[string]struct{ body, want string }{
		"unknown action": {"shortcut \"nope\" {\n  keys = \"off\"\n}\n", `c.hcl:1:10: unknown action "nope" (known: ears)`},
		"duplicate": {"shortcut \"ears\" {\n  keys = \"off\"\n}\nshortcut \"ears\" {\n  keys = \"off\"\n}\n",
			`c.hcl:4:10: shortcut "ears" is already set at line 1`},
		"bad combo":       {"shortcut \"ears\" {\n  keys = \"ctrl+alt+nonsense\"\n}\n", "c.hcl:2:10: keys: "},
		"no modifier":     {"shortcut \"ears\" {\n  keys = \"F8\"\n}\n", "c.hcl:2:10: keys: "},
		"keys not string": {"shortcut \"ears\" {\n  keys = [\"a\"]\n}\n", "c.hcl:2:10: keys must be a string"},
		"no keys":         {"shortcut \"ears\" {\n}\n", `c.hcl:1:1: shortcut "ears" has no keys`},
		"no label":        {"shortcut {\n}\n", "c.hcl:1:1: a shortcut takes one label"},
		"two labels":      {"shortcut \"a\" \"b\" {\n}\n", "c.hcl:1:1: a shortcut takes one label"},
		"unknown inner":   {"shortcut \"ears\" {\n  keys = \"off\"\n  key = 2\n}\n", `c.hcl:3:3: unknown setting "key" (known: keys)`},
		"nested block":    {"shortcut \"ears\" {\n  keys = \"off\"\n  inner {\n  }\n}\n", "c.hcl:3:3: a shortcut holds no block"},
		"unknown setting": {"colour = 1\n", `c.hcl:1:1: unknown setting "colour" (known: fallback)`},
		"unknown block":   {"bogus {\n}\n", `c.hcl:1:1: unknown block "bogus" (known: shortcut)`},
		// A bad entry is reported at its own position, not at the list start.
		"bad modifier":     {"fallback = [\"ctrl\", \"bogus\"]\n", "c.hcl:1:21: fallback: "},
		"fallback null":    {"fallback = null\n", "c.hcl:1:12: fallback must be a list"},
		"fallback cmd":     {"fallback = [\"cmd\"]\n", "c.hcl:1:"},
		"fallback string":  {"fallback = \"ctrl\"\n", "c.hcl:1:12: fallback must be a list"},
		"syntax":           {"shortcut \"ears\" {\n", "c.hcl:"},
		"syntax at no run": {"= 1\n", "c.hcl:1:"},
	} {
		dir := t.TempDir()
		p := filepath.Join(dir, "c.hcl")
		if err := os.WriteFile(p, []byte(c.body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadConfig(p)
		if err == nil {
			t.Errorf("%s: no error", name)
			continue
		}
		// Findings carry the whole path; compare from the file name.
		msg := strings.ReplaceAll(err.Error(), dir+string(filepath.Separator), "")
		if !strings.Contains(msg, c.want) {
			t.Errorf("%s: %q does not contain %q", name, msg, c.want)
		}
	}
	// Everything wrong is reported at once, in file order.
	dir := t.TempDir()
	p := filepath.Join(dir, "c.hcl")
	body := "shortcut \"nope\" {\n  keys = \"off\"\n}\nfallback = [\"bogus\"]\ncolour = 1\n"
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := loadConfig(p)
	if err == nil {
		t.Fatal("no error")
	}
	lines := strings.Split(err.Error(), "\n")
	if len(lines) != 3 || !strings.Contains(lines[0], ":1:10:") || !strings.Contains(lines[1], ":4:13:") || !strings.Contains(lines[2], ":5:1:") {
		t.Fatalf("findings: %q", lines)
	}
}
