package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeExe(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "notchd")
	if err := os.WriteFile(p, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func run(t *testing.T, args ...string) (string, error) {
	t.Helper()
	var out bytes.Buffer
	cmd := RootCmd()
	cmd.SetArgs(args)
	cmd.SetOut(&out)
	cmd.SetErr(&out)
	err := cmd.Execute()
	return out.String(), err
}

func TestBuildWritesImageAndChecksum(t *testing.T) {
	exe := fakeExe(t, "#!/bin/sh\n")
	dmg := filepath.Join(t.TempDir(), "Notchd-v9.9.9-arm64.dmg")
	out, err := run(t, "--exe", exe, "--version", "v9.9.9", "--out", dmg)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(dmg)
	if err != nil || st.Size() < 1024 {
		t.Fatalf("image missing or tiny: %v %v", st, err)
	}
	sidecar, err := os.ReadFile(dmg + ".sha256")
	if err != nil {
		t.Fatal(err)
	}
	want, err := sha256File(dmg)
	if err != nil {
		t.Fatal(err)
	}
	if string(sidecar) != want+"  Notchd-v9.9.9-arm64.dmg\n" {
		t.Fatalf("sidecar = %q", sidecar)
	}
	if !strings.HasPrefix(out, want) {
		t.Fatalf("stdout = %q", out)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(dmg), ".mkdmg-*"))
	if len(left) != 0 {
		t.Fatalf("work directory left behind: %v", left)
	}
}

// The same inputs give the same bytes, so anyone can rebuild a release asset
// from its tag and compare checksums.
func TestBuildIsReproducible(t *testing.T) {
	exe := fakeExe(t, "#!/bin/sh\necho hi\n")
	var sums [2]string
	for i := range sums {
		dmg := filepath.Join(t.TempDir(), "n.dmg")
		if _, err := run(t, "--exe", exe, "--version", "v1.2.3", "--out", dmg); err != nil {
			t.Fatal(err)
		}
		s, err := sha256File(dmg)
		if err != nil {
			t.Fatal(err)
		}
		sums[i] = s
	}
	if sums[0] != sums[1] {
		t.Fatalf("two builds differ: %s vs %s", sums[0], sums[1])
	}
}

func TestBuildRefusals(t *testing.T) {
	exe := fakeExe(t, "x")
	dir := t.TempDir()
	cases := map[string][]string{
		"no exe":      {"--version", "v1", "--out", filepath.Join(dir, "a.dmg")},
		"no version":  {"--exe", exe, "--out", filepath.Join(dir, "a.dmg")},
		"no out":      {"--exe", exe, "--version", "v1"},
		"out not dmg": {"--exe", exe, "--version", "v1", "--out", filepath.Join(dir, "a.zip")},
		"missing exe": {"--exe", filepath.Join(dir, "nope"), "--version", "v1", "--out", filepath.Join(dir, "a.dmg")},
		"stray arg":   {"x", "--exe", exe, "--version", "v1", "--out", filepath.Join(dir, "a.dmg")},
	}
	for name, args := range cases {
		if _, err := run(t, args...); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if m, _ := filepath.Glob(filepath.Join(dir, "*")); len(m) != 0 {
		t.Errorf("a refusal left files behind: %v", m)
	}
}

func TestArtIsDeterministicPNG(t *testing.T) {
	a, err := backgroundPNG()
	if err != nil {
		t.Fatal(err)
	}
	b, _ := backgroundPNG()
	if !bytes.Equal(a, b) || !bytes.HasPrefix(a, []byte("\x89PNG")) {
		t.Fatal("background not a stable PNG")
	}
	i, err := iconPNG(64)
	if err != nil || !bytes.HasPrefix(i, []byte("\x89PNG")) {
		t.Fatalf("icon: %v", err)
	}
}
