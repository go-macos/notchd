package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-macos/hotkey"
	"github.com/go-macos/notchd/client"
	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/notchd/internal/server"
)

// No test may claim a real system-wide hot key.
func init() {
	registerHotkey = func(hotkey.Combo, *hotkey.Options) (hotkeyHandle, error) {
		return &fakeHotkey{}, errors.New("no hot keys in tests")
	}
}

type fakeHotkey struct {
	ch          chan hotkey.Event
	combo       hotkey.Combo
	wanted      hotkey.Combo
	substituted bool
	closed      bool
}

func (f *fakeHotkey) C() <-chan hotkey.Event { return f.ch }
func (f *fakeHotkey) Close() error           { f.closed = true; return nil }
func (f *fakeHotkey) Combo() hotkey.Combo    { return f.combo }
func (f *fakeHotkey) Wanted() hotkey.Combo   { return f.wanted }
func (f *fakeHotkey) Substituted() bool      { return f.substituted }

// claim is what useHotkey saw of the one registration.
type claim struct {
	combo hotkey.Combo
	opts  *hotkey.Options
}

func useHotkey(t *testing.T, h hotkeyHandle, err error) *claim {
	t.Helper()
	old := registerHotkey
	t.Cleanup(func() { registerHotkey = old })
	got := new(claim)
	registerHotkey = func(c hotkey.Combo, o *hotkey.Options) (hotkeyHandle, error) {
		got.combo, got.opts = c, o
		return h, err
	}
	return got
}

func TestEarsVerbs(t *testing.T) {
	d, sock := startDaemon(t)
	for _, c := range []struct{ verb, want string }{
		{"fold", "folded"},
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

func TestShortcutLine(t *testing.T) {
	for _, c := range []struct {
		in   client.EarsInfo
		want string
	}{
		{client.EarsInfo{}, "shortcut: none"},
		{client.EarsInfo{Shortcut: "⌃⌥⌘F8"}, "shortcut: ⌃⌥⌘F8"},
		{client.EarsInfo{Shortcut: "⌃⇧⌥⌘F8", Wanted: "⌃⌥⌘F8"}, "shortcut: ⌃⇧⌥⌘F8 (asked for ⌃⌥⌘F8, it was taken)"},
		{client.EarsInfo{Wanted: "⌃⌥⌘F8"}, "shortcut: none (asked for ⌃⌥⌘F8, it could not be claimed)"},
	} {
		if got := shortcutLine(c.in); got != c.want {
			t.Errorf("%+v: %q, want %q", c.in, got, c.want)
		}
	}
}

// status reports what was GRANTED; the verbs that act print the state alone.
func TestEarsStatusReportsTheShortcut(t *testing.T) {
	_, sock := startDaemon(t)
	if out, err := run(t, "ears", "--socket", sock, "status"); err != nil || out != "unfolded\nshortcut: none\n" {
		t.Fatalf("status: %q, %v", out, err)
	}
	if out, err := run(t, "ears", "--socket", sock, "fold"); err != nil || out != "folded\n" {
		t.Fatalf("fold: %q, %v", out, err)
	}
}

func TestEarsStatusFromARunningDaemon(t *testing.T) {
	sock := filepath.Join(shortDir(t), "s", "n.sock")
	cmd := RootCmd()
	cmd.SetErr(&lockedBuffer{})
	rep := &server.Shortcut{Granted: "⌃⇧⌥⌘F8", Wanted: "⌃⌥⌘F8"}
	done := make(chan error, 1)
	go func() { done <- serve(cmd, sock, &fakeDisplay{}, core.Config{}, rep) }()
	waitFor(t, "the socket", func() bool { _, err := os.Stat(sock); return err == nil })
	out, err := run(t, "ears", "--socket", sock, "status")
	if err != nil || out != "unfolded\nshortcut: ⌃⇧⌥⌘F8 (asked for ⌃⌥⌘F8, it was taken)\n" {
		t.Fatalf("status: %q, %v", out, err)
	}
	if err := terminate(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

func TestEarsStateWords(t *testing.T) {
	if earsState(true) != "folded" || earsState(false) != "unfolded" {
		t.Fatal("earsState")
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
	go func() { done <- serve(cmd, sock, &fakeDisplay{}, core.Config{}, nil, step("a"), step("b")) }()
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

	conf := filepath.Join(home, "c.hcl")
	if err := os.WriteFile(conf, []byte("shortcut \"ears\" {\n  keys = \"off\"\n}\n"), 0o600); err != nil {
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
	conf := filepath.Join(t.TempDir(), "c.hcl")
	if err := os.WriteFile(conf, []byte("shortcut \"ears\" {\n  keys = \"ctrl+nonsense\"\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := run(t, "start", "--config", conf, "--socket", filepath.Join(shortDir(t), "s.sock"))
	if err == nil || !strings.Contains(err.Error(), "c.hcl:2:10") {
		t.Fatalf("a bad config: %v", err)
	}
}
