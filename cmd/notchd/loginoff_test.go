package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-macos/servicemanagement"
)

// tempConfigDir points the user config dir at a fresh directory for one test.
func tempConfigDir(t *testing.T) string {
	t.Helper()
	old, dir := userConfigDir, t.TempDir()
	userConfigDir = func() (string, error) { return dir, nil }
	t.Cleanup(func() { userConfigDir = old })
	return dir
}

// withLogin puts f in the place of SMAppService for one test.
func withLogin(t *testing.T, f *fakeLogin) {
	t.Helper()
	old := mainApp
	mainApp = func() loginService { return f }
	t.Cleanup(func() { mainApp = old })
}

const installedBundle = "/Applications/Notchd.app"

// TestLoginOffHolds: after `login --off` a launch registers nothing, until
// `login` is asked for again.
func TestLoginOffHolds(t *testing.T) {
	tempConfigDir(t)
	f := &fakeLogin{st: servicemanagement.Enabled}
	withLogin(t, f)

	if got := registerAtLaunch(installedBundle); f.reg != 1 || got != f.st.String() {
		t.Fatalf("first launch: %q reg=%d", got, f.reg)
	}
	// Twice: turning off what is off already is not a mistake of the file.
	for range 2 {
		if _, err := run(t, "login", "--off"); err != nil {
			t.Fatal(err)
		}
	}
	if got := registerAtLaunch(installedBundle); f.reg != 1 || !strings.Contains(got, "turned off with `notchd login --off`") {
		t.Fatalf("launch after --off: %q reg=%d", got, f.reg)
	}
	if _, err := run(t, "login"); err != nil || f.reg != 2 {
		t.Fatalf("login: %v reg=%d", err, f.reg)
	}
	if got := registerAtLaunch(installedBundle); f.reg != 3 || got != f.st.String() {
		t.Fatalf("launch after login: %q reg=%d", got, f.reg)
	}
}

// TestLoginOffHoldsWhenUnregisterFails: the refusal is kept, and the failure is
// still reported.
func TestLoginOffHoldsWhenUnregisterFails(t *testing.T) {
	tempConfigDir(t)
	boom := errors.New("boom")
	f := &fakeLogin{unregErr: boom}
	withLogin(t, f)
	if _, err := run(t, "login", "--off"); !errors.Is(err, boom) {
		t.Fatalf("--off: %v", err)
	}
	if got := registerAtLaunch(installedBundle); f.reg != 0 {
		t.Fatalf("launch after a failed --off: %q reg=%d", got, f.reg)
	}
}

// TestLoginRefusedKeepsTheOff: a registration macOS refuses does not turn the
// login item on again.
func TestLoginRefusedKeepsTheOff(t *testing.T) {
	tempConfigDir(t)
	boom := errors.New("boom")
	f := &fakeLogin{}
	withLogin(t, f)
	if _, err := run(t, "login", "--off"); err != nil {
		t.Fatal(err)
	}
	f.regErr = boom
	if _, err := run(t, "login"); !errors.Is(err, boom) {
		t.Fatalf("login: %v", err)
	}
	if off, err := loginIsOff(); err != nil || !off {
		t.Fatalf("off = %v, %v", off, err)
	}
}

// TestLoginOffNoConfigDir: without a config dir a launch registers nothing and
// says why; the commands report it, and --off still unregisters.
func TestLoginOffNoConfigDir(t *testing.T) {
	tempConfigDir(t)
	boom := errors.New("no config dir")
	userConfigDir = func() (string, error) { return "", boom }
	f := &fakeLogin{}
	withLogin(t, f)
	if got := registerAtLaunch(installedBundle); f.reg != 0 || !strings.Contains(got, boom.Error()) {
		t.Fatalf("launch: %q reg=%d", got, f.reg)
	}
	if _, err := run(t, "login", "--off"); !errors.Is(err, boom) || f.unreg != 1 {
		t.Fatalf("--off: %v unreg=%d", err, f.unreg)
	}
	if _, err := run(t, "login"); !errors.Is(err, boom) {
		t.Fatalf("login: %v", err)
	}
}

// TestLoginOffUnwritable: a config dir that is a regular file holds no record.
// Nothing is registered at launch, since the answer cannot be read.
func TestLoginOffUnwritable(t *testing.T) {
	dir := tempConfigDir(t)
	if err := os.WriteFile(filepath.Join(dir, "notchd"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	f := &fakeLogin{}
	withLogin(t, f)
	// The error is the one of the directory that could not be made, not of the
	// file that could not be written in it.
	_, err := run(t, "login", "--off")
	var pe *fs.PathError
	if !errors.As(err, &pe) || pe.Op != "mkdir" || f.unreg != 1 {
		t.Fatalf("--off: %v unreg=%d", err, f.unreg)
	}
	if got := registerAtLaunch(installedBundle); f.reg != 0 || !strings.HasPrefix(got, "not registered: cannot tell") {
		t.Fatalf("launch: %q reg=%d", got, f.reg)
	}
	if _, err := run(t, "login"); err == nil {
		t.Fatal("login said nothing of a record it could not remove")
	}
}
