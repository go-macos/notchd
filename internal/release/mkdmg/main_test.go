package main

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-macos/appbundle"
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
	pkg := filepath.Join(filepath.Dir(dmg), "Notchd-v9.9.9-arm64.pkg")
	if st, err := os.Stat(pkg); err != nil || st.Size() < 512 {
		t.Fatalf("package missing or tiny: %v %v", st, err)
	}
	pkgSum, err := sha256File(pkg)
	if err != nil {
		t.Fatal(err)
	}
	side, err := os.ReadFile(pkg + ".sha256")
	if err != nil || string(side) != pkgSum+"  Notchd-v9.9.9-arm64.pkg\n" {
		t.Fatalf("package sidecar = %q (%v)", side, err)
	}
	left, _ := filepath.Glob(filepath.Join(filepath.Dir(dmg), ".mkdmg-*"))
	if len(left) != 0 {
		t.Fatalf("work directory left behind: %v", left)
	}
}

// The executable is lower-case while the bundle keeps its Finder name; the
// plist and the file under Contents/MacOS follow from the Spec.
func TestBundleSpecKeepsTheFinderNameAndLowercasesTheExecutable(t *testing.T) {
	var got appbundle.Spec
	old := buildBundle
	t.Cleanup(func() { buildBundle = old })
	buildBundle = func(s appbundle.Spec) (appbundle.Bundle, error) {
		got = s
		return old(s)
	}
	exe := fakeExe(t, "#!/bin/sh\necho hi\n")
	dmg := filepath.Join(t.TempDir(), "Notchd-v9.9.9-arm64.dmg")
	if _, err := run(t, "--exe", exe, "--version", "v9.9.9", "--out", dmg); err != nil {
		t.Fatal(err)
	}
	if got.Name != "Notchd" || got.ExecutableName != "notchd" {
		t.Fatalf("Name %q, ExecutableName %q", got.Name, got.ExecutableName)
	}
}

// The same inputs give the same bytes, so anyone can rebuild a release asset
// from its tag and compare checksums.
func TestBuildIsReproducible(t *testing.T) {
	exe := fakeExe(t, "#!/bin/sh\necho hi\n")
	var sums [2]string
	for i := range sums {
		// HFS+ dates have one-second resolution: a wall-clock leak shows
		// only when the two builds fall in different seconds.
		if i > 0 {
			time.Sleep(1100 * time.Millisecond)
		}
		dmg := filepath.Join(t.TempDir(), "n.dmg")
		if _, err := run(t, "--exe", exe, "--version", "v1.2.3", "--out", dmg); err != nil {
			t.Fatal(err)
		}
		s, err := sha256File(dmg)
		if err != nil {
			t.Fatal(err)
		}
		sums[i] = s
		p, err := sha256File(filepath.Join(filepath.Dir(dmg), "n.pkg"))
		if err != nil {
			t.Fatal(err)
		}
		sums[i] += p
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

func TestSequenceStopsAtTheFirstFailure(t *testing.T) {
	boom := errors.New("boom")
	var ran []int
	step := func(n int, err error) func() error {
		return func() error { ran = append(ran, n); return err }
	}
	if err := sequence(step(1, nil), step(2, boom), step(3, nil)); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if len(ran) != 2 {
		t.Fatalf("ran %v, want steps 1 and 2 only", ran)
	}
	if err := sequence(step(4, nil)); err != nil {
		t.Fatal(err)
	}
}

func TestRemoveIfExists(t *testing.T) {
	dir := t.TempDir()
	if err := removeIfExists(filepath.Join(dir, "absent")); err != nil {
		t.Fatalf("absent path: %v", err)
	}
	f := filepath.Join(dir, "f")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := removeIfExists(f); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f); err == nil {
		t.Fatal("file still there")
	}
	full := filepath.Join(dir, "full")
	if err := os.MkdirAll(filepath.Join(full, "x"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := removeIfExists(full); err == nil {
		t.Fatal("a non-empty directory was removed without error")
	}
}

func TestStampingAMissingPathFails(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "nope")
	if err := stamp(missing); err == nil {
		t.Error("stamp accepted a missing directory")
	}
	if err := stampFiles(missing); err == nil {
		t.Error("stampFiles accepted a missing file")
	}
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := stampFiles(f, missing); err == nil {
		t.Error("stampFiles ignored the failure of the second file")
	}
	if err := stamp(filepath.Dir(f)); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(f)
	if !st.ModTime().Equal(epoch) {
		t.Errorf("mtime = %v, want %v", st.ModTime(), epoch)
	}
}

func TestWriteSumOfAMissingFileFails(t *testing.T) {
	p := filepath.Join(t.TempDir(), "nope.pkg")
	if _, err := writeSum(p); err == nil {
		t.Fatal("a missing file was summed")
	}
	if _, err := os.Stat(p + ".sha256"); err == nil {
		t.Fatal("a sidecar was written for a missing file")
	}
}

func TestSHA256OfAMissingFileFails(t *testing.T) {
	if _, err := sha256File(filepath.Join(t.TempDir(), "nope")); err == nil {
		t.Fatal("no error")
	}
}

func TestEncoderFailureIsReported(t *testing.T) {
	boom := errors.New("encoder down")
	old := pngEncode
	pngEncode = func(io.Writer, image.Image) error { return boom }
	defer func() { pngEncode = old }()
	if _, err := iconPNG(16); !errors.Is(err, boom) {
		t.Errorf("iconPNG: %v", err)
	}
	if _, err := backgroundPNG(); !errors.Is(err, boom) {
		t.Errorf("backgroundPNG: %v", err)
	}
	if _, err := icns(); !errors.Is(err, boom) {
		t.Errorf("icns: %v", err)
	}
	exe := fakeExe(t, "x")
	dmg := filepath.Join(t.TempDir(), "a.dmg")
	if _, err := build(exe, "v1", dmg); !errors.Is(err, boom) {
		t.Errorf("build: %v", err)
	}
	if m, _ := filepath.Glob(filepath.Join(filepath.Dir(dmg), "*")); len(m) != 0 {
		t.Errorf("a failed build left files: %v", m)
	}
}

func TestBuildFailsWhenTheOutputDirectoryCannotBeMade(t *testing.T) {
	exe := fakeExe(t, "x")
	blocker := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocker, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := build(exe, "v1", filepath.Join(blocker, "sub", "a.dmg")); err == nil {
		t.Fatal("accepted an output below a regular file")
	}
}

func TestClamp(t *testing.T) {
	for _, c := range []struct{ v, lo, hi, want float64 }{
		{5, 1, 9, 5}, {0, 1, 9, 1}, {10, 1, 9, 9}, {1, 1, 9, 1}, {9, 1, 9, 9},
	} {
		if got := clamp(c.v, c.lo, c.hi); got != c.want {
			t.Errorf("clamp(%v,%v,%v) = %v, want %v", c.v, c.lo, c.hi, got, c.want)
		}
	}
}

func TestIconPixels(t *testing.T) {
	b, err := iconPNG(100)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
		t.Error("the corner is not transparent")
	}
	if _, _, _, a := img.At(99, 99).RGBA(); a != 0 {
		t.Error("the far corner is not transparent")
	}
	if r, g, bl, _ := img.At(50, 80).RGBA(); r>>8 != 0x2b || g>>8 != 0x3a || bl>>8 != 0x55 {
		t.Errorf("body colour = %x %x %x", r>>8, g>>8, bl>>8)
	}
	if r, _, _, _ := img.At(50, 10).RGBA(); r>>8 != 0x05 {
		t.Errorf("the notch is not drawn: r=%x", r>>8)
	}
	// Just left of the notch bar, still body.
	if r, _, _, _ := img.At(20, 10).RGBA(); r>>8 != 0x2b {
		t.Errorf("left of the notch: r=%x", r>>8)
	}
	// The rounded bottom corner of the notch is cut away.
	if r, _, _, _ := img.At(30, 29).RGBA(); r>>8 != 0x2b {
		t.Errorf("notch corner not rounded: r=%x", r>>8)
	}
}

func TestBackgroundPixels(t *testing.T) {
	b, err := backgroundPNG()
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if got := img.Bounds().Size(); got.X != windowW || got.Y != windowH {
		t.Fatalf("size = %v", got)
	}
	ink := func(x, y int) bool { r, _, _, _ := img.At(x, y).RGBA(); return r>>8 == 0x9a }
	if ink(5, 5) {
		t.Error("field is inked")
	}
	if !ink(appX+120, appY) || !ink(appX+120, appY-3) || !ink(appX+120, appY+3) {
		t.Error("shaft missing")
	}
	if ink(appX+120, appY-4) || ink(appX+120, appY+4) {
		t.Error("shaft too thick")
	}
	tip := linkX - 70
	// The head is widest at x=tip and narrows to a point at tip-26.
	if !ink(tip, appY-26) || !ink(tip, appY+26) || !ink(tip-26, appY) {
		t.Error("head missing")
	}
	if ink(tip, appY-27) || ink(tip-26, appY-1) || ink(tip-26, appY+1) {
		t.Error("head too wide")
	}
	if ink(tip+1, appY) {
		t.Error("head overshoots its tip")
	}
}
