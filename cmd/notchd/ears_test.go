package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-macos/hotkey"
	"github.com/go-macos/notchd/internal/core"
)

// No test may claim a real system-wide hot key.
func init() {
	registerHotkey = func(hotkey.Combo) (hotkeyHandle, error) { return &fakeHotkey{}, errors.New("no hot keys in tests") }
}

type fakeHotkey struct {
	ch          chan hotkey.Event
	combo       hotkey.Combo
	substituted bool
	closed      bool
}

func (f *fakeHotkey) C() <-chan hotkey.Event { return f.ch }
func (f *fakeHotkey) Close() error           { f.closed = true; return nil }
func (f *fakeHotkey) Combo() hotkey.Combo    { return f.combo }
func (f *fakeHotkey) Substituted() bool      { return f.substituted }

func useHotkey(t *testing.T, h hotkeyHandle, err error) *hotkey.Combo {
	t.Helper()
	old := registerHotkey
	t.Cleanup(func() { registerHotkey = old })
	got := new(hotkey.Combo)
	registerHotkey = func(c hotkey.Combo) (hotkeyHandle, error) { *got = c; return h, err }
	return got
}

func TestEarsVerbs(t *testing.T) {
	d, sock := startDaemon(t)
	for _, c := range []struct{ verb, want string }{
		{"status", "unfolded"},
		{"fold", "folded"},
		{"status", "folded"},
		{"fold", "folded"},
		{"toggle", "unfolded"},
		{"toggle", "folded"},
		{"unfold", "unfolded"},
	} {
		out, err := run(t, "ears", "--socket", sock, c.verb)
		if err != nil || out != c.want+"\n" {
			t.Fatalf("ears %s: %q, %v; want %q", c.verb, out, err, c.want)
		}
	}
	got := d.folded()
	want := []bool{true, false, true, false}
	if len(got) != len(want) {
		t.Fatalf("display saw %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("display saw %v, want %v", got, want)
		}
	}
}

func TestEarsNoDaemon(t *testing.T) {
	if _, err := run(t, "ears", "--socket", filepath.Join(shortDir(t), "none.sock"), "fold"); err == nil {
		t.Fatal("no daemon: no error")
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if _, err := run(t, "ears", "fold"); err == nil {
		t.Fatal("no home directory: no error")
	}
}

func TestEarsStateWords(t *testing.T) {
	if earsState(true) != "folded" || earsState(false) != "unfolded" {
		t.Fatal("earsState")
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "c.json")
		if err := os.WriteFile(p, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	c, err := loadConfig(filepath.Join(dir, "absent.json"))
	if err != nil || c.EarsHotkey != DefaultEarsHotkey {
		t.Fatalf("absent: %+v, %v", c, err)
	}
	if c, err = loadConfig(write(`{"ears_hotkey": "⌥⌘E"}`)); err != nil || c.EarsHotkey != "⌥⌘E" {
		t.Fatalf("custom: %+v, %v", c, err)
	}
	if c, err = loadConfig(write(`{"ears_hotkey": "off"}`)); err != nil || c.EarsHotkey != hotkeyOff {
		t.Fatalf("off: %+v, %v", c, err)
	}
	if c, err = loadConfig(write(`{}`)); err != nil || c.EarsHotkey != DefaultEarsHotkey {
		t.Fatalf("empty object: %+v, %v", c, err)
	}
	for name, body := range map[string]string{
		"bad key":   `{"ears_hotkey": "ctrl+alt+nonsense"}`,
		"unknown":   `{"ears_hotkye": "off"}`,
		"not json":  `ears`,
		"empty":     ``,
		"too large": `{"ears_hotkey": "` + strings.Repeat("x", maxConfigBytes) + `"}`,
	} {
		if _, err := loadConfig(write(body)); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	if _, err := loadConfig(dir); err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Errorf("a directory as the config: %v", err)
	}
	// The limit is on the size of the file: a valid file of exactly the limit
	// is read, one byte more is refused before it is parsed.
	pad := func(n int) string {
		const doc = `{"ears_hotkey":"off"}`
		return doc + strings.Repeat(" ", n-len(doc))
	}
	if c, err := loadConfig(write(pad(maxConfigBytes))); err != nil || c.EarsHotkey != hotkeyOff {
		t.Errorf("a file of exactly the limit: %+v, %v", c, err)
	}
	if _, err := loadConfig(write(pad(maxConfigBytes + 1))); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("a file over the limit: %v", err)
	}
	if os.Geteuid() != 0 {
		p := filepath.Join(t.TempDir(), "locked.json")
		if err := os.WriteFile(p, []byte(`{}`), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(p); err == nil || errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "permission denied") {
			t.Errorf("an unreadable config: %v", err)
		}
	}
	if _, err := loadConfig(write(`{"ears_hotkey": "ctrl+alt+nonsense"}`)); err == nil || !strings.Contains(err.Error(), "c.json") {
		t.Errorf("the error does not name the file: %v", err)
	}
}

func TestStateRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "state.json")
	if loadState(p).EarsFolded {
		t.Fatal("absent state is folded")
	}
	if err := saveState(p, fileState{EarsFolded: true}); err != nil {
		t.Fatal(err)
	}
	if !loadState(p).EarsFolded {
		t.Fatal("saved state not read back")
	}
	if err := saveState(p, fileState{}); err != nil {
		t.Fatal(err)
	}
	if loadState(p).EarsFolded {
		t.Fatal("overwritten state not read back")
	}
	left, err := os.ReadDir(filepath.Dir(p))
	if err != nil || len(left) != 1 {
		t.Fatalf("temporary files left behind: %v, %v", left, err)
	}
	st, err := os.Stat(filepath.Dir(p))
	if err != nil || st.Mode().Perm() != 0o700 {
		t.Fatalf("state directory mode: %v, %v", st, err)
	}
	if err := os.WriteFile(p, []byte("garbage"), 0o600); err != nil {
		t.Fatal(err)
	}
	if loadState(p).EarsFolded {
		t.Fatal("garbage state is folded")
	}
	// A file that is read in part and then refused must not leave its first
	// half behind: the second value has the wrong type.
	if err := os.WriteFile(p, []byte(`{"ears_folded": true, "ears_folded": 3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if loadState(p).EarsFolded {
		t.Fatal("a refused state was partly applied")
	}
}

func TestSaveStateFails(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// The directory that could not be made is reported, not the write after it.
	var pe *fs.PathError
	if err := saveState(filepath.Join(file, "state.json"), fileState{}); !errors.As(err, &pe) || pe.Op != "mkdir" {
		t.Errorf("a file as the directory: %v", err)
	}
	// The destination is a non-empty directory: the rename fails.
	dst := filepath.Join(dir, "state.json")
	if err := os.MkdirAll(filepath.Join(dst, "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := saveState(dst, fileState{}); err == nil {
		t.Error("a directory as the state: no error")
	}
	if _, err := os.Stat(dst + ".tmp"); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the temporary file was left behind: %v", err)
	}
	// The temporary name is taken by a directory: the write fails, the
	// error says so, and the existing state is untouched.
	d2 := t.TempDir()
	if err := os.Mkdir(filepath.Join(d2, "state.json.tmp"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := saveState(filepath.Join(d2, "state.json"), fileState{}); !errors.As(err, &pe) || pe.Op != "open" {
		t.Errorf("a directory as the temporary file: %v", err)
	}
}

func TestStateDir(t *testing.T) {
	old := userConfigDir
	defer func() { userConfigDir = old }()
	userConfigDir = func() (string, error) { return "/cfg", nil }
	if d, err := stateDir(); err != nil || d != filepath.Join("/cfg", "notchd") {
		t.Fatalf("stateDir: %q, %v", d, err)
	}
	userConfigDir = func() (string, error) { return "", errors.New("no") }
	if _, err := stateDir(); err == nil {
		t.Fatal("stateDir: no error")
	}
}

func TestEarsHotkeyStep(t *testing.T) {
	newArbiter := func() (*core.Arbiter, *fakeDisplay) {
		d := &fakeDisplay{}
		return core.New(d, core.Config{}), d
	}
	t.Run("off", func(t *testing.T) {
		got := useHotkey(t, nil, errors.New("must not be called"))
		var log bytes.Buffer
		c := RootCmd()
		c.SetErr(&log)
		a, _ := newArbiter()
		earsHotkey(c, hotkeyOff)(a)()
		if *got != (hotkey.Combo{}) || log.Len() != 0 {
			t.Fatalf("off registered a hot key or logged: %q", log.String())
		}
	})
	t.Run("unparsable", func(t *testing.T) {
		var log bytes.Buffer
		c := RootCmd()
		c.SetErr(&log)
		a, _ := newArbiter()
		earsHotkey(c, "ctrl+nonsense")(a)()
		if !strings.Contains(log.String(), "ears hot key:") {
			t.Fatalf("log: %q", log.String())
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
		earsHotkey(c, DefaultEarsHotkey)(a)()
		if !strings.Contains(log.String(), "unavailable: taken") || strings.Count(log.String(), "\n") != 1 || h.closed {
			t.Fatalf("log: %q, closed %v", log.String(), h.closed)
		}
	})
	for _, sub := range []bool{false, true} {
		name := "claimed"
		if sub {
			name = "substituted"
		}
		t.Run(name, func(t *testing.T) {
			combo, err := hotkey.ParseCombo(DefaultEarsHotkey)
			if err != nil {
				t.Fatal(err)
			}
			h := &fakeHotkey{ch: make(chan hotkey.Event), combo: combo, substituted: sub}
			got := useHotkey(t, h, nil)
			var log bytes.Buffer
			c := RootCmd()
			c.SetErr(&log)
			a, d := newArbiter()
			stop := earsHotkey(c, DefaultEarsHotkey)(a)
			if *got != combo {
				t.Fatalf("registered %v, want %v", *got, combo)
			}
			if strings.Contains(log.String(), "was taken") != sub {
				t.Fatalf("log: %q", log.String())
			}
			h.ch <- hotkey.Event{Combo: combo}
			h.ch <- hotkey.Event{Combo: combo}
			h.ch <- hotkey.Event{Combo: combo}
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
		combo, _ := hotkey.ParseCombo(DefaultEarsHotkey)
		h := &fakeHotkey{ch: make(chan hotkey.Event), combo: combo}
		useHotkey(t, h, nil)
		var log lockedBuffer
		c := RootCmd()
		c.SetErr(&log)
		d := &fakeDisplay{foldErr: errors.New("boom")}
		a := core.New(d, core.Config{})
		stop := earsHotkey(c, DefaultEarsHotkey)(a)
		h.ch <- hotkey.Event{Combo: combo}
		stop()
		if !strings.Contains(log.String(), "notchd: ears: boom") {
			t.Fatalf("log: %q", log.String())
		}
	})
}

func TestServeRunsTheStepsAndStopsThem(t *testing.T) {
	dir := shortDir(t)
	sock := filepath.Join(dir, "s", "n.sock")
	var order []string
	step := func(name string) func(*core.Arbiter) func() {
		return func(a *core.Arbiter) func() {
			if a == nil {
				t.Error("step got no arbiter")
			}
			order = append(order, "start "+name)
			return func() { order = append(order, "stop "+name) }
		}
	}
	cmd := RootCmd()
	var log lockedBuffer
	cmd.SetErr(&log)
	done := make(chan error, 1)
	go func() { done <- serve(cmd, sock, &fakeDisplay{}, core.Config{}, step("a"), step("b")) }()
	waitFor(t, "the socket", func() bool { _, err := os.Stat(sock); return err == nil })
	if err := terminate(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return")
	}
	if got := strings.Join(order, ","); got != "start a,start b,stop b,stop a" {
		t.Fatalf("order: %s", got)
	}
}

func TestStartPersistsTheEars(t *testing.T) {
	home := shortDir(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	state := filepath.Join(cfgDir, "notchd", "state.json")
	if err := saveState(state, fileState{EarsFolded: true}); err != nil {
		t.Fatal(err)
	}
	old := runStart
	defer func() { runStart = old }()
	fake := &fakeDisplay{}
	runStart = func(fn func(core.Display) error) error { return fn(fake) }

	sock := filepath.Join(home, "n.sock")
	cmd := RootCmd()
	var log lockedBuffer
	cmd.SetArgs([]string{"start", "--socket", sock})
	cmd.SetOut(&log)
	cmd.SetErr(&log)
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	waitFor(t, "the socket", func() bool { _, err := os.Stat(sock); return err == nil })

	if f := fake.folded(); len(f) != 1 || !f[0] {
		t.Fatalf("the saved state was not applied at start: %v", f)
	}
	if out, err := run(t, "ears", "--socket", sock, "unfold"); err != nil || out != "unfolded\n" {
		t.Fatalf("unfold: %q, %v", out, err)
	}
	if loadState(state).EarsFolded {
		t.Fatal("unfold was not saved")
	}
	if out, err := run(t, "ears", "--socket", sock, "fold"); err != nil || out != "folded\n" {
		t.Fatalf("fold: %q, %v", out, err)
	}
	if !loadState(state).EarsFolded {
		t.Fatal("fold was not saved")
	}
	if err := terminate(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestStartReportsASaveFailure(t *testing.T) {
	home := shortDir(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	// A file where the state directory should be: reading works (absent), saving fails.
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cfgDir, "notchd"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := runStart
	defer func() { runStart = old }()
	runStart = func(fn func(core.Display) error) error { return fn(&fakeDisplay{}) }

	conf := filepath.Join(home, "c.json")
	if err := os.WriteFile(conf, []byte(`{"ears_hotkey":"off"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sock := filepath.Join(home, "n.sock")
	cmd := RootCmd()
	var log lockedBuffer
	cmd.SetArgs([]string{"start", "--socket", sock, "--config", conf})
	cmd.SetOut(&log)
	cmd.SetErr(&log)
	done := make(chan error, 1)
	go func() { done <- cmd.Execute() }()
	waitFor(t, "the socket", func() bool { _, err := os.Stat(sock); return err == nil })
	if _, err := run(t, "ears", "--socket", sock, "fold"); err != nil {
		t.Fatal(err)
	}
	if err := terminate(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(log.String(), "saving the ears state") {
		t.Fatalf("log: %q", log.String())
	}
}

func TestStartRefusesABadConfig(t *testing.T) {
	old := runStart
	defer func() { runStart = old }()
	runStart = func(func(core.Display) error) error { return errors.New("the display loop was reached") }
	conf := filepath.Join(t.TempDir(), "c.json")
	if err := os.WriteFile(conf, []byte(`{"ears_hotkey":"ctrl+nonsense"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, "start", "--config", conf, "--socket", filepath.Join(shortDir(t), "s.sock"))
	if err == nil || !strings.Contains(err.Error(), "c.json") {
		t.Fatalf("a bad config: %v", err)
	}
}
