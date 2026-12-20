package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/servicemanagement"
)

// lockedBuffer is a bytes.Buffer safe for the daemon's goroutines to write.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

// terminate sends SIGTERM to this process, as launchd would stop the daemon.
// Process.Signal (not syscall.Kill) so the test files compile everywhere.
func terminate() error {
	p, err := os.FindProcess(os.Getpid())
	if err != nil {
		return err
	}
	return p.Signal(syscall.SIGTERM)
}

func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for i := 0; i < 250; i++ {
		if ok() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func TestCtlCommandsFailWithoutADaemon(t *testing.T) {
	sock := filepath.Join(shortDir(t), "absent.sock")
	for _, args := range [][]string{
		{"ear", "--text", "x", "--hold", "1ms"},
		{"menu", "a", "--timeout", "1s"},
		{"notify", "x", "--duration", "1ms"},
		{"ping"},
	} {
		out, err := run(t, append([]string{"ctl", "--socket", sock}, args...)...)
		if err == nil {
			t.Errorf("ctl %v succeeded without a daemon: %q", args, out)
		}
	}
	// No --socket and no home directory: the default path cannot be found.
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if out, err := run(t, "ctl", "ping"); err == nil {
		t.Fatalf("ping found a default socket without a home: %q", out)
	}
}

func TestCtlReportsWhatTheDaemonRefuses(t *testing.T) {
	_, sock := startDaemon(t)
	long := strings.Repeat("x", 300)
	labels := make([]string, 65)
	for i := range labels {
		labels[i] = "l"
	}
	for name, args := range map[string][]string{
		"ear":    {"ear", "--text", long, "--hold", "1ms"},
		"menu":   append([]string{"menu"}, labels...),
		"notify": {"notify", long, "--duration", "1ms"},
	} {
		// The deadline keeps a swallowed refusal from waiting for an answer.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		var out bytes.Buffer
		c := RootCmd()
		c.SetArgs(append([]string{"ctl", "--socket", sock}, args...))
		c.SetOut(&out)
		c.SetErr(&out)
		err := c.ExecuteContext(ctx)
		cancel()
		if err == nil || errors.Is(err, context.DeadlineExceeded) {
			t.Errorf("%s: the daemon's refusal was not reported: %v %q", name, err, out.String())
		}
	}
}

func TestCtlMenuReportsAStreamThatEnds(t *testing.T) {
	d, sock, stop := startDaemonStop(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		c := RootCmd()
		c.SetArgs([]string{"ctl", "--socket", sock, "menu", "a", "b", "--timeout", "60s"})
		c.SetOut(io.Discard)
		c.SetErr(io.Discard)
		done <- c.ExecuteContext(ctx)
	}()
	waitFor(t, "the menu to be shown", func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.sel != nil
	})
	stop()
	if err := <-done; err == nil || !strings.Contains(err.Error(), "event stream ended") {
		t.Fatalf("menu after the daemon died: %v", err)
	}
}

func TestStartRefusesBeforeTheDisplayLoop(t *testing.T) {
	reached := errors.New("the display loop was reached")
	old := runStart
	defer func() { runStart = old }()
	runStart = func(func(core.Display) error) error { return reached }

	_, err := run(t, "start", "--priorities", filepath.Join(t.TempDir(), "none.json"))
	if err == nil || errors.Is(err, reached) || !strings.Contains(err.Error(), "none.json") {
		t.Fatalf("a missing priorities file: %v", err)
	}

	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if _, err := run(t, "start"); err == nil || errors.Is(err, reached) {
		t.Fatalf("no home directory, no --socket: %v", err)
	}

	// A socket named, but no home to keep the config and state in.
	if _, err := run(t, "start", "--socket", filepath.Join(shortDir(t), "s.sock")); err == nil || errors.Is(err, reached) {
		t.Fatalf("no home directory, --socket given: %v", err)
	}

	// The state directory is found but the default socket is not: the
	// environment still names no home for the socket's own lookup.
	oldDir := userConfigDir
	userConfigDir = func() (string, error) { return t.TempDir(), nil }
	_, err = run(t, "start")
	userConfigDir = oldDir
	if err == nil || errors.Is(err, reached) {
		t.Fatalf("no default socket: %v", err)
	}

	// With everything in order the loop is reached and its verdict returned.
	t.Setenv("HOME", t.TempDir())
	if _, err := run(t, "start", "--socket", filepath.Join(shortDir(t), "s.sock")); !errors.Is(err, reached) {
		t.Fatalf("start did not reach the loop: %v", err)
	}
}

func TestStartRunsTheDaemon(t *testing.T) {
	for _, trace := range []bool{false, true} {
		name := "quiet"
		if trace {
			name = "trace"
		}
		t.Run(name, func(t *testing.T) {
			dir := shortDir(t)
			t.Setenv("HOME", dir)
			t.Setenv("XDG_CONFIG_HOME", "")
			sock := filepath.Join(dir, "s", "n.sock")
			prios := filepath.Join(dir, "p.json")
			if err := os.WriteFile(prios, []byte(`{"notchd-ctl": 7}`), 0o600); err != nil {
				t.Fatal(err)
			}
			old := runStart
			defer func() { runStart = old }()
			fake := &fakeDisplay{}
			runStart = func(fn func(core.Display) error) error { return fn(fake) }

			args := []string{"start", "--socket", sock, "--priorities", prios}
			if trace {
				args = append(args, "--trace")
			}
			var log lockedBuffer
			cmd := RootCmd()
			cmd.SetArgs(args)
			cmd.SetOut(&log)
			cmd.SetErr(&log)
			done := make(chan error, 1)
			go func() { done <- cmd.ExecuteContext(context.Background()) }()
			waitFor(t, "the socket", func() bool { _, err := os.Stat(sock); return err == nil })

			if _, err := run(t, "ctl", "--socket", sock, "ear", "--text", "X", "--hold", "100ms"); err != nil {
				t.Fatal(err)
			}
			if err := terminate(); err != nil {
				t.Fatal(err)
			}
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("start: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("start did not stop on SIGTERM")
			}

			got := log.String()
			if !strings.Contains(got, "listening on "+sock) {
				t.Errorf("no listening line: %q", got)
			}
			for _, s := range []string{`trace: ears L="X"`, "priority 7"} {
				if has := strings.Contains(got, s); has != trace {
					t.Errorf("log contains %q = %v, want %v: %q", s, has, trace, got)
				}
			}
		})
	}
}

func TestBundleFailures(t *testing.T) {
	boom := errors.New("no executable")
	old := executable
	defer func() { executable = old }()
	executable = func() (string, error) { return "", boom }
	if _, err := run(t, "bundle", "--dir", t.TempDir()); !errors.Is(err, boom) {
		t.Fatalf("executable failure: %v", err)
	}
	executable = old

	file := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := run(t, "bundle", "--dir", file); err == nil {
		t.Fatalf("a bundle was built inside a regular file: %q", out)
	}
}

type fakeLogin struct {
	reg, unreg                int
	regErr, unregErr, statErr error
	st                        servicemanagement.Status
}

func (f *fakeLogin) Register() error   { f.reg++; return f.regErr }
func (f *fakeLogin) Unregister() error { f.unreg++; return f.unregErr }
func (f *fakeLogin) Status() (servicemanagement.Status, error) {
	return f.st, f.statErr
}

func TestLogin(t *testing.T) {
	old := mainApp
	defer func() { mainApp = old }()
	tempConfigDir(t)
	with := func(f *fakeLogin, args ...string) (string, error) {
		mainApp = func() loginService { return f }
		return run(t, append([]string{"login"}, args...)...)
	}

	f := &fakeLogin{st: servicemanagement.RequiresApproval}
	out, err := with(f)
	want := f.st.String() + "\n" + f.st.Advice() + "\n"
	if err != nil || out != want || f.reg != 1 || f.unreg != 0 {
		t.Fatalf("requires approval: %q %v reg=%d unreg=%d, want %q", out, err, f.reg, f.unreg, want)
	}

	f = &fakeLogin{st: servicemanagement.Enabled}
	out, err = with(f)
	if f.st.Advice() != "" {
		t.Fatal("Enabled now carries advice; this test must change")
	}
	if err != nil || out != f.st.String()+"\n" {
		t.Fatalf("enabled: %q %v", out, err)
	}

	f = &fakeLogin{}
	if out, err = with(f, "--off"); err != nil || out != "" || f.reg != 0 || f.unreg != 1 {
		t.Fatalf("--off: %q %v reg=%d unreg=%d", out, err, f.reg, f.unreg)
	}

	boom := errors.New("boom")
	if _, err = with(&fakeLogin{unregErr: boom}, "--off"); !errors.Is(err, boom) {
		t.Fatalf("--off failure: %v", err)
	}
	f = &fakeLogin{regErr: boom}
	if out, err = with(f); !errors.Is(err, boom) || out != "" {
		t.Fatalf("register failure: %q %v", out, err)
	}
	if out, err = with(&fakeLogin{statErr: boom}); !errors.Is(err, boom) || out != "" {
		t.Fatalf("status failure: %q %v", out, err)
	}
}
