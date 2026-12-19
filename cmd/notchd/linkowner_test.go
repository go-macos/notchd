//go:build !windows

package main

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/go-macos/appbundle"
)

// builtBundle assembles a real bundle named name with the given identifier and
// returns the path of its notchd executable.
func builtBundle(t *testing.T, name, identifier string) (bundle, exe string) {
	t.Helper()
	dir := t.TempDir()
	src := filepath.Join(dir, "src")
	if err := os.WriteFile(src, []byte("x"), 0o755); err != nil {
		t.Fatal(err)
	}
	b, err := appbundle.Build(appbundle.Spec{
		Dir: dir, Name: name, ExecutableName: "notchd", Identifier: identifier,
		Version: "1", Executable: src,
	})
	if err != nil {
		t.Fatal(err)
	}
	return b.Path, filepath.Join(b.Path, "Contents", "MacOS", "notchd")
}

// plantLink points the command link of a fresh home at old.
func plantLink(t *testing.T, old string) (link, bundle string) {
	t.Helper()
	home, link, bundle := linkFixture(t)
	prepareDir(t, home)
	if err := os.Symlink(old, link); err != nil {
		t.Fatal(err)
	}
	return link, bundle
}

// A renamed copy is Notchd's by its identifier: launching another copy repoints
// the link (#18).
func TestEnsureLinkRepointsARenamedCopy(t *testing.T) {
	_, old := builtBundle(t, "Notchd copy", Identifier)
	link, bundle := plantLink(t, old)
	if r, err := ensureLink(bundle); err != nil || r != linkRepointed {
		t.Fatalf("ensureLink = %q, %v", r, err)
	}
	mustLinkTo(t, link, filepath.Join(bundle, "Contents", "MacOS", "notchd"))
}

// The name Notchd.app does not make a bundle ours when its Info.plist is there
// and says otherwise, or says nothing readable.
func TestEnsureLinkLeavesAForeignNotchdAppAlone(t *testing.T) {
	_, foreign := builtBundle(t, "Notchd", "com.example.notchd")
	binary := filepath.Join(bundleWithInfo(t, "Notchd.app", bplistHugeKey), "Contents", "MacOS", "notchd")
	for name, old := range map[string]string{"another identifier": foreign, "unreadable": binary} {
		t.Run(name, func(t *testing.T) {
			link, bundle := plantLink(t, old)
			if _, err := ensureLink(bundle); err == nil || !strings.Contains(err.Error(), "left alone") {
				t.Fatalf("err = %v; want a refusal", err)
			}
			mustLinkTo(t, link, old)
		})
	}
}

// A Notchd.app that is still there without a readable Info.plist is not a
// deleted install: its name proves nothing.
func TestEnsureLinkLeavesABundleWithoutInfoPlistAlone(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, info string){
		"no Info.plist": func(*testing.T, string) {},
		"a dangling Info.plist": func(t *testing.T, info string) {
			if err := os.Symlink(filepath.Join(t.TempDir(), "gone"), info); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			present, old := builtBundle(t, "Notchd", Identifier)
			info := filepath.Join(present, "Contents", "Info.plist")
			if err := os.Remove(info); err != nil {
				t.Fatal(err)
			}
			spoil(t, info)
			link, bundle := plantLink(t, old)
			if _, err := ensureLink(bundle); err == nil || !strings.Contains(err.Error(), "left alone") {
				t.Fatalf("err = %v; want a refusal", err)
			}
			mustLinkTo(t, link, old)

			// Once the bundle itself is gone, the name is enough.
			if err := os.RemoveAll(present); err != nil {
				t.Fatal(err)
			}
			if r, err := ensureLink(bundle); err != nil || r != linkRepointed {
				t.Fatalf("after the removal: ensureLink = %q, %v", r, err)
			}
		})
	}
}

// What only resembles Notchd's executable is somebody else's (#17).
func TestEnsureLinkLeavesLookAlikesAlone(t *testing.T) {
	_, other := builtBundle(t, "MyNotchd", "com.example.mynotchd")
	for name, old := range map[string]string{
		"another app, present":        other,
		"another app, gone":           "/Gone/MyNotchd.app/Contents/MacOS/notchd",
		"not in MacOS":                "/Applications/Notchd.app/Contents/Helpers/notchd",
		"suffix of the MacOS folder":  "/Applications/Notchd.app/Contents/NotMacOS/notchd",
		"not in Contents":             "/Applications/Notchd.app/Other/MacOS/notchd",
		"a short path":                "/notchd",
		"renamed copy, gone, unknown": "/Gone/Notchd copy.app/Contents/MacOS/notchd",
	} {
		t.Run(name, func(t *testing.T) {
			link, bundle := plantLink(t, old)
			if _, err := ensureLink(bundle); err == nil || !strings.Contains(err.Error(), "left alone") {
				t.Fatalf("err = %v; want a refusal", err)
			}
			mustLinkTo(t, link, old)
		})
	}
}

// An Info.plist that cannot be trusted identifies nothing, and never blocks or
// costs memory.
func TestBundleIdentifierRefusesABadInfoPlist(t *testing.T) {
	valid := func(t *testing.T) (bundle, info string, data []byte) {
		t.Helper()
		bundle, _ = builtBundle(t, "Copy", Identifier)
		info = filepath.Join(bundle, "Contents", "Info.plist")
		data, err := os.ReadFile(info)
		if err != nil {
			t.Fatal(err)
		}
		return bundle, info, data
	}
	replace := func(t *testing.T, info string, data []byte) {
		t.Helper()
		if err := os.WriteFile(info, data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("at the limit", func(t *testing.T) {
		bundle, info, data := valid(t)
		replace(t, info, append(data, bytes.Repeat([]byte("\n"), maxInfoPlist-len(data))...))
		if got, err := bundleIdentifier(bundle); err != nil || got != Identifier {
			t.Errorf("identifier = %q, %v", got, err)
		}
	})
	t.Run("one byte over the limit", func(t *testing.T) {
		bundle, info, data := valid(t)
		replace(t, info, append(data, bytes.Repeat([]byte("\n"), maxInfoPlist+1-len(data))...))
		if got, err := bundleIdentifier(bundle); err == nil || !strings.Contains(err.Error(), "larger than") || got != "" {
			t.Errorf("identifier = %q, %v", got, err)
		}
	})
	t.Run("no bundle", func(t *testing.T) {
		if got, err := bundleIdentifier(filepath.Join(t.TempDir(), "Gone.app")); !errors.Is(err, fs.ErrNotExist) || got != "" {
			t.Errorf("identifier = %q, %v", got, err)
		}
	})
	t.Run("stat fails", func(t *testing.T) {
		bundle, _, _ := valid(t)
		failure := errors.New("stat failed")
		// The file information is valid, so only the error can refuse it.
		statFile = func(f *os.File) (fs.FileInfo, error) {
			fi, err := f.Stat()
			return fi, errors.Join(err, failure)
		}
		t.Cleanup(func() { statFile = (*os.File).Stat })
		if got, err := bundleIdentifier(bundle); !errors.Is(err, failure) || got != "" {
			t.Errorf("identifier = %q, %v", got, err)
		}
	})
	t.Run("not a plist", func(t *testing.T) {
		bundle, info, _ := valid(t)
		replace(t, info, []byte("<plist><dict><key>CFBundleIdentifier"))
		if got, err := bundleIdentifier(bundle); err == nil || !strings.Contains(err.Error(), info) || got != "" {
			t.Errorf("identifier = %q, %v", got, err)
		}
	})
	t.Run("unreadable", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads anything")
		}
		bundle, info, _ := valid(t)
		if err := os.Chmod(info, 0); err != nil {
			t.Fatal(err)
		}
		if got, err := bundleIdentifier(bundle); !errors.Is(err, fs.ErrPermission) || got != "" {
			t.Errorf("identifier = %q, %v", got, err)
		}
	})
	// Nobody writes to this one: a blocking open would never return.
	t.Run("a FIFO without a writer", func(t *testing.T) {
		bundle, info, _ := valid(t)
		if err := os.Remove(info); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(info, 0o644); err != nil {
			t.Fatal(err)
		}
		answer := make(chan error, 1)
		go func() {
			_, err := bundleIdentifier(bundle)
			answer <- err
		}()
		select {
		case err := <-answer:
			if err == nil || !strings.Contains(err.Error(), "not a regular file") {
				t.Errorf("err = %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Error("the open blocks")
			// A writer releases the blocked open, so the goroutine ends.
			if fd, err := syscall.Open(info, syscall.O_WRONLY|syscall.O_NONBLOCK, 0); err == nil {
				_ = syscall.Close(fd)
				<-answer
			}
		}
	})
	t.Run("a FIFO", func(t *testing.T) {
		bundle, info, data := valid(t)
		if err := os.Remove(info); err != nil {
			t.Fatal(err)
		}
		if err := syscall.Mkfifo(info, 0o644); err != nil {
			t.Fatal(err)
		}
		// A writer offers a valid plist, so code that did open the FIFO would
		// answer wrongly instead of hanging this test.
		done := make(chan struct{})
		go func() {
			defer close(done)
			_ = os.WriteFile(info, data, 0o644)
		}()
		t.Cleanup(func() {
			// A non-blocking reader releases a writer nobody read from.
			fd, err := syscall.Open(info, syscall.O_RDONLY|syscall.O_NONBLOCK, 0)
			if err != nil {
				t.Error(err)
				return
			}
			<-done
			_ = syscall.Close(fd)
		})
		if got, err := bundleIdentifier(bundle); err == nil || !strings.Contains(err.Error(), "not a regular file") || got != "" {
			t.Errorf("identifier = %q, %v", got, err)
		}
	})
}

// A launch from the disk image or from a translocated copy leaves the link as
// it is, and makes none (#19).
func TestEnsureLinkFromATemporaryLocation(t *testing.T) {
	const installed = "/Applications/Notchd.app/Contents/MacOS/notchd"
	for _, from := range []string{
		"/Volumes/Notchd/Notchd.app",
		"/private/var/folders/ab/cd/T/AppTranslocation/0F-1/d/Notchd.app",
	} {
		t.Run(from, func(t *testing.T) {
			link, _ := plantLink(t, installed)
			if _, err := ensureLink(from); err == nil || !strings.Contains(err.Error(), "not an installed copy") {
				t.Fatalf("err = %v; want a refusal", err)
			}
			mustLinkTo(t, link, installed)

			home := t.TempDir()
			t.Setenv("HOME", home)
			if _, err := ensureLink(from); err == nil {
				t.Fatal("no refusal in an empty home")
			}
			if ents, err := os.ReadDir(home); err != nil || len(ents) != 0 {
				t.Errorf("the home was written to: %v, %v", ents, err)
			}
		})
	}
}

func TestIsTemporaryLocationAcceptsInstalledCopies(t *testing.T) {
	for _, p := range []string{
		"/Applications/Notchd.app",
		"/Users/me/Applications/Notchd.app",
		"/Users/me/Volumes/Notchd.app",
		"/System/Volumes/Data/Applications/Notchd.app",
		"/VolumesOfMine/Notchd.app",
		"/Users/me/MyAppTranslocation/Notchd.app",
	} {
		if isTemporaryLocation(p) {
			t.Errorf("%s is called temporary", p)
		}
	}
}
