//go:build darwin && live

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// safeBuf is a buffer a process writes while the test reads.
type safeBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func waitLog(t *testing.T, b *safeBuf, want string, d time.Duration) {
	t.Helper()
	end := time.Now().Add(d)
	for time.Now().Before(end) {
		if strings.Contains(b.String(), want) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("daemon never logged %q; log:\n%s", want, b.String())
}

// TestLiveContention runs the real daemon on the real notch (build tag live,
// NOTCHD_APP = the executable inside notchd.app) and two client processes that
// want the same ear: the first keeps it, and killing it hands the ear to the
// other one; killing that clears the ear.
func TestLiveContention(t *testing.T) {
	app := os.Getenv("NOTCHD_APP")
	if app == "" {
		t.Skip("NOTCHD_APP not set")
	}
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(cfg, "notchd")
	sock := filepath.Join(dir, "live-test.sock")

	log := &safeBuf{}
	daemon := exec.Command(app, "start", "--socket", sock, "--trace")
	daemon.Stderr = log
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = daemon.Process.Kill(); _ = daemon.Wait() }()
	waitLog(t, log, "listening", 10*time.Second)

	client := func(name string) *exec.Cmd {
		c := exec.Command(app, "ctl", "--socket", sock, "--app", name, "ear", "--side", "left", "--text", name, "--symbol", "star.fill", "--hold", "5m")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		return c
	}
	a := client("alpha")
	defer func() { _ = a.Process.Kill(); _ = a.Wait() }()
	waitLog(t, log, `L="alpha"`, 10*time.Second)

	b := client("beta")
	defer func() { _ = b.Process.Kill(); _ = b.Wait() }()
	waitLog(t, log, "opened by beta", 10*time.Second)
	time.Sleep(500 * time.Millisecond)
	if strings.Contains(log.String(), `L="beta"`) {
		t.Fatalf("beta took the ear from an equal-priority owner; log:\n%s", log.String())
	}

	// An expanded panel on the real notch: a notification shows, then hides.
	n := exec.Command(app, "ctl", "--socket", sock, "--app", "gamma", "notify", "hello", "--duration", "2s", "--progress", "0.4")
	if err := n.Run(); err != nil {
		t.Fatal(err)
	}
	waitLog(t, log, `show "hello"`, 10*time.Second)
	waitLog(t, log, "trace: hide", 10*time.Second)

	start := time.Now()
	if err := a.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = a.Wait()
	waitLog(t, log, `L="beta"`, 10*time.Second)
	t.Logf("alpha killed -> beta's ear shown after %v", time.Since(start))

	start = time.Now()
	if err := b.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	_ = b.Wait()
	waitLog(t, log, `L="" R=""`, 10*time.Second)
	t.Logf("beta killed -> ears cleared after %v", time.Since(start))
}
