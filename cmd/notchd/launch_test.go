package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-macos/appbundle"
	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/servicemanagement"
)

// TestBareLaunch: with no arguments, outside a bundle the program prints its
// help and registers nothing; inside notchd.app it registers the login item,
// then runs the daemon.
func TestBareLaunch(t *testing.T) {
	oldApp, oldRun, oldStart := mainApp, runningBundle, runStart
	defer func() { mainApp, runningBundle, runStart = oldApp, oldRun, oldStart }()
	tempConfigDir(t)

	f := &fakeLogin{st: servicemanagement.Enabled}
	mainApp = func() loginService { return f }
	started := 0
	runStart = func(func(core.Display) error) error { started++; return nil }

	runningBundle = func() (appbundle.Bundle, bool) { return appbundle.Bundle{}, false }
	out, err := run(t)
	if err != nil || !strings.Contains(out, "Usage") || f.reg != 0 || started != 0 {
		t.Fatalf("outside a bundle: %q %v reg=%d started=%d", out, err, f.reg, started)
	}

	home := t.TempDir()
	t.Setenv("HOME", home)
	bundlePath := filepath.Join(t.TempDir(), "Notchd.app")
	runningBundle = func() (appbundle.Bundle, bool) {
		return appbundle.Bundle{Path: bundlePath, Name: "Notchd"}, true
	}
	out, err = run(t)
	if err != nil || f.reg != 1 || started != 1 || !strings.Contains(out, "login item: "+f.st.String()) {
		t.Fatalf("inside a bundle: %q %v reg=%d started=%d", out, err, f.reg, started)
	}
	// The command line is linked to this bundle's executable, and said so.
	if !strings.Contains(out, "command link: created") {
		t.Errorf("no command link line: %q", out)
	}
	if got, err := os.Readlink(filepath.Join(home, ".local", "bin", "notchd")); err != nil ||
		got != filepath.Join(bundlePath, "Contents", "MacOS", "notchd") {
		t.Errorf("link = %q, %v", got, err)
	}
	// A link that cannot be made is reported and does not stop the daemon.
	if err := os.Remove(filepath.Join(home, ".local", "bin", "notchd")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, ".local", "bin", "notchd"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	out, err = run(t)
	if err != nil || started != 2 || !strings.Contains(out, "command link:") || !strings.Contains(out, "left alone") {
		t.Fatalf("link refused: %q %v started=%d", out, err, started)
	}
	started = 1

	// A refused registration is reported and does not stop the daemon.
	boom := errors.New("boom")
	f = &fakeLogin{regErr: boom}
	out, err = run(t)
	if err != nil || started != 2 || !strings.Contains(out, "login item: boom") {
		t.Fatalf("registration refused: %q %v started=%d", out, err, started)
	}

	// A status that cannot be read is not an error either.
	f = &fakeLogin{statErr: boom}
	if out, err = run(t); err != nil || started != 3 || !strings.Contains(out, "login item: registered; its status cannot be read: boom") {
		t.Fatalf("status unreadable: %q %v started=%d", out, err, started)
	}

	// From the disk image the daemon runs, but nothing is registered.
	installed := bundlePath
	bundlePath = "/Volumes/Notchd/Notchd.app"
	f = &fakeLogin{st: servicemanagement.Enabled}
	out, err = run(t)
	if err != nil || started != 4 || f.reg != 0 || !strings.Contains(out, "login item: "+bundlePath+" is not an installed copy") {
		t.Fatalf("from the disk image: %q %v reg=%d started=%d", out, err, f.reg, started)
	}
	bundlePath, started = installed, 3

	// An unknown word is still refused rather than starting the daemon.
	if _, err = run(t, "frobnicate"); err == nil || started != 3 {
		t.Fatalf("unknown argument: %v started=%d", err, started)
	}
}
