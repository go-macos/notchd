package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-macos/notchd/internal/core"
)

// fakeDisplay records what the arbiter draws.
type fakeDisplay struct {
	mu          sync.Mutex
	left, right string
	shown       []string
	hides       int
	sel         func(int)
	folds       []bool
	foldErr     error
}

func (f *fakeDisplay) FoldEars(b bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.folds = append(f.folds, b)
	return f.foldErr
}

func (f *fakeDisplay) folded() []bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]bool(nil), f.folds...)
}

func (f *fakeDisplay) SetEars(l, r *core.EarSpec) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.left, f.right = earText(l), earText(r)
	return nil
}

func (f *fakeDisplay) Show(p core.Panel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.shown = append(f.shown, p.Title)
	f.sel = p.Select
	return nil
}

func (f *fakeDisplay) Hide() error { f.mu.Lock(); f.hides++; f.mu.Unlock(); return nil }

func (f *fakeDisplay) ears() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.left, f.right
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	c := RootCmd()
	c.SetArgs(args)
	c.SetOut(&out)
	c.SetErr(&out)
	err := c.ExecuteContext(context.Background())
	return out.String(), err
}

// startDaemon serves a fake display on a short socket path and returns it.
func startDaemon(t *testing.T) (*fakeDisplay, string) {
	t.Helper()
	d, sock, _ := startDaemonStop(t)
	return d, sock
}

// startDaemonStop is startDaemon with the means to stop the daemon early; the
// stop is idempotent and runs again at cleanup.
func startDaemonStop(t *testing.T) (*fakeDisplay, string, func()) {
	t.Helper()
	dir, err := os.MkdirTemp("", "nd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	sock := filepath.Join(dir, "s", "n.sock")
	d := &fakeDisplay{}
	cmd := RootCmd()
	var log bytes.Buffer
	cmd.SetErr(&log)
	done := make(chan error, 1)
	go func() { done <- serve(cmd, sock, d, core.Config{}, nil) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			if err := terminate(); err != nil {
				t.Error(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Errorf("serve: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Error("serve did not stop on SIGTERM")
			}
		})
	}
	t.Cleanup(stop)
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(sock); err == nil {
			return d, sock, stop
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("daemon never listened")
	return nil, "", nil
}

func TestLoadPriorities(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if m, err := loadPriorities(""); m != nil || err != nil {
		t.Fatalf("no path: %v %v", m, err)
	}
	m, err := loadPriorities(write("ok.json", `{"a": 3, "b": -1}`))
	if err != nil || m["a"] != 3 || m["b"] != -1 || len(m) != 2 {
		t.Fatalf("ok: %v %v", m, err)
	}
	if _, err := loadPriorities(filepath.Join(dir, "missing.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a missing file was read")
	}
	if _, err := loadPriorities(write("bad.json", `{"a": "x"}`)); err == nil || !strings.Contains(err.Error(), "bad.json") {
		t.Fatalf("bad JSON: %v", err)
	}
	big := write("big.json", `{"`+strings.Repeat("a", maxPrioritiesBytes)+`": 1}`)
	if _, err := loadPriorities(big); err == nil || !strings.Contains(err.Error(), "larger") {
		t.Fatalf("oversized file: %v", err)
	}
	exact := `{"a":1}` + strings.Repeat(" ", maxPrioritiesBytes-len(`{"a":1}`))
	if _, err := loadPriorities(write("exact.json", exact)); err != nil {
		t.Fatalf("a file of exactly the cap was refused: %v", err)
	}
}

func TestCtlAgainstADaemon(t *testing.T) {
	d, sock := startDaemon(t)

	out, err := run(t, "ctl", "--socket", sock, "ping")
	if err != nil || out != "ok\n" {
		t.Fatalf("ping: %q %v", out, err)
	}

	if _, err := run(t, "ctl", "--socket", sock, "ear", "--side", "right", "--text", "R", "--symbol", "star", "--hold", "300ms"); err != nil {
		t.Fatal(err)
	}
	// The session closed with the command: its ear is gone.
	if l, r := d.ears(); l != "" || r != "" {
		t.Fatalf("ears after the session closed: %q %q", l, r)
	}

	if _, err := run(t, "ctl", "--socket", sock, "notify", "hello", "--duration", "100ms", "--progress", "0.5"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	shown := append([]string(nil), d.shown...)
	d.mu.Unlock()
	if len(shown) != 1 || shown[0] != "hello" {
		t.Fatalf("shown: %v", shown)
	}

	if _, err := run(t, "ctl", "--socket", sock, "ear", "--side", "middle"); err == nil || !strings.Contains(err.Error(), "left or right") {
		t.Fatalf("bad side: %v", err)
	}
	out, err = run(t, "ctl", "--socket", sock, "menu", "one", "two", "--timeout", "1s")
	if err != nil || out != "dismissed\n" {
		t.Fatalf("an unanswered menu: %q %v", out, err)
	}
}

func TestCtlMenuPrintsTheChosenRow(t *testing.T) {
	d, sock := startDaemon(t)
	type res struct {
		out string
		err error
	}
	done := make(chan res, 1)
	go func() {
		out, err := run(t, "ctl", "--socket", sock, "menu", "one", "two", "--timeout", "20s")
		done <- res{out, err}
	}()
	for i := 0; i < 200; i++ {
		d.mu.Lock()
		sel := d.sel
		d.mu.Unlock()
		if sel != nil {
			sel(1)
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	r := <-done
	if r.err != nil || r.out != "1\n" {
		t.Fatalf("chosen row: %q %v", r.out, r.err)
	}
}

func TestCtlLeftEarAndNoDaemon(t *testing.T) {
	d, sock := startDaemon(t)
	done := make(chan error, 1)
	go func() {
		_, err := run(t, "ctl", "--socket", sock, "ear", "--text", "L", "--hold", "700ms")
		done <- err
	}()
	var l string
	for i := 0; i < 100 && l != "L"; i++ {
		time.Sleep(20 * time.Millisecond)
		l, _ = d.ears()
	}
	if l != "L" {
		t.Fatalf("left ear = %q", l)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}

	if _, err := run(t, "ctl", "--socket", sock+".absent", "ping"); err == nil {
		t.Fatal("ping without a daemon succeeded")
	}
}

func TestTraceDisplay(t *testing.T) {
	var w bytes.Buffer
	f := &fakeDisplay{}
	tr := traceDisplay{Display: f, w: &w}
	if err := tr.SetEars(&core.EarSpec{Text: "x"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := tr.Show(core.Panel{Title: "t", Rows: []core.Row{{Label: "r"}}}); err != nil {
		t.Fatal(err)
	}
	if err := tr.Hide(); err != nil {
		t.Fatal(err)
	}
	want := "trace: ears L=\"x\" R=\"\"\ntrace: show \"t\" rows=1\ntrace: hide\n"
	if w.String() != want {
		t.Fatalf("trace = %q, want %q", w.String(), want)
	}
	if l, _ := f.ears(); l != "x" || len(f.shown) != 1 || f.hides != 1 {
		t.Fatal("trace did not forward to the display")
	}
}

func TestBundle(t *testing.T) {
	dir := t.TempDir()
	out, err := run(t, "bundle", "--dir", dir)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "notchd.app")
	if strings.TrimSpace(out) != want {
		t.Fatalf("bundle printed %q, want %q", out, want)
	}
	plist, err := os.ReadFile(filepath.Join(want, "Contents", "Info.plist"))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{Identifier, "LSUIElement"} {
		if !bytes.Contains(plist, []byte(s)) {
			t.Fatalf("Info.plist lacks %s", s)
		}
	}
}

// TestMain keeps every test of the package out of the user's own home: one that
// names no directory writes in one that goes away, and not where the installed
// Notchd reads. It sets the environment, and not userConfigDir, so that a test
// naming its own HOME still gets the directory the system derives from it.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "notchd-home")
	if err != nil {
		panic(err)
	}
	for name, value := range map[string]string{"HOME": dir, "XDG_CONFIG_HOME": ""} {
		if err := os.Setenv(name, value); err != nil {
			panic(err)
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestLoginOutsideABundleFails(t *testing.T) {
	tempConfigDir(t)
	if _, err := run(t, "login"); err == nil {
		t.Fatal("login outside a bundle succeeded")
	}
	if _, err := run(t, "login", "--off"); err == nil {
		t.Fatal("login --off outside a bundle succeeded")
	}
}

func TestServeRefusesARunningDaemon(t *testing.T) {
	_, sock := startDaemon(t)
	if err := serve(RootCmd(), sock, &fakeDisplay{}, core.Config{}, nil); err == nil {
		t.Fatal("a second daemon took the socket")
	}
}

func TestMainReportsErrors(t *testing.T) {
	old, oldArgs := osExit, os.Args
	defer func() { osExit, os.Args = old, oldArgs }()
	code := -1
	osExit = func(c int) { code = c }
	os.Args = []string{"notchd", "no-such-command"}
	main()
	if code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
	code = -1
	os.Args = []string{"notchd", "--version"}
	main()
	if code != -1 {
		t.Fatalf("--version exited %d", code)
	}
}
