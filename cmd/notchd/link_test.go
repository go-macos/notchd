//go:build !windows

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// linkFixture is a temporary HOME, the link's path in it, and the executable
// of a bundle that really exists.
func linkFixture(t *testing.T) (home, link, bundle string) {
	t.Helper()
	home = t.TempDir()
	t.Setenv("HOME", home)
	bundle = filepath.Join(t.TempDir(), "Notchd.app")
	if err := os.MkdirAll(filepath.Join(bundle, "Contents", "MacOS"), 0o755); err != nil {
		t.Fatal(err)
	}
	return home, filepath.Join(home, ".local", "bin", "notchd"), bundle
}

func mustLinkTo(t *testing.T, link, want string) {
	t.Helper()
	got, err := os.Readlink(link)
	if err != nil || got != want {
		t.Fatalf("Readlink(%s) = %q, %v; want %q", link, got, err, want)
	}
}

func prepareDir(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, ".local", "bin")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestEnsureLinkFresh(t *testing.T) {
	home, link, bundle := linkFixture(t)
	r, err := ensureLink(bundle)
	if err != nil || r != linkCreated {
		t.Fatalf("ensureLink = %q, %v", r, err)
	}
	mustLinkTo(t, link, filepath.Join(bundle, "Contents", "MacOS", "notchd"))
	fi, err := os.Stat(filepath.Dir(link))
	if err != nil || fi.Mode().Perm() != 0o755 {
		t.Errorf("~/.local/bin = %v, %v", fi, err)
	}
	// No temporary link left behind.
	ents, _ := os.ReadDir(filepath.Dir(link))
	if len(ents) != 1 {
		t.Errorf("entries in %s/.local/bin: %v", home, ents)
	}
}

func TestEnsureLinkAlreadyCorrect(t *testing.T) {
	_, link, bundle := linkFixture(t)
	if _, err := ensureLink(bundle); err != nil {
		t.Fatal(err)
	}
	r, err := ensureLink(bundle)
	if err != nil || r != linkCurrent {
		t.Fatalf("second call = %q, %v", r, err)
	}
	mustLinkTo(t, link, filepath.Join(bundle, "Contents", "MacOS", "notchd"))
}

func TestEnsureLinkRepointsStaleNotchdLinks(t *testing.T) {
	for name, old := range map[string]string{
		"dangling older install": "/Gone/Notchd.app/Contents/MacOS/Notchd",
		"v0.2.0 capital":         "/Applications/Notchd.app/Contents/MacOS/Notchd",
		"lower-case":             "/Elsewhere/Notchd.app/Contents/MacOS/notchd",
	} {
		t.Run(name, func(t *testing.T) {
			home, link, bundle := linkFixture(t)
			prepareDir(t, home)
			if err := os.Symlink(old, link); err != nil {
				t.Fatal(err)
			}
			r, err := ensureLink(bundle)
			if err != nil || r != linkRepointed {
				t.Fatalf("ensureLink = %q, %v", r, err)
			}
			mustLinkTo(t, link, filepath.Join(bundle, "Contents", "MacOS", "notchd"))
		})
	}
}

func TestEnsureLinkRelativeLinkIsResolved(t *testing.T) {
	home, link, bundle := linkFixture(t)
	dir := prepareDir(t, home)
	rel, err := filepath.Rel(dir, filepath.Join(bundle, "Contents", "MacOS", "notchd"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(rel, link); err != nil {
		t.Fatal(err)
	}
	r, err := ensureLink(bundle)
	if err != nil || r != linkCurrent {
		t.Fatalf("a relative link to the right place = %q, %v", r, err)
	}
}

func TestEnsureLinkNeverOverwritesWhatIsNotOurs(t *testing.T) {
	cases := map[string]func(t *testing.T, link string){
		"regular file": func(t *testing.T, link string) {
			if err := os.WriteFile(link, []byte("mine"), 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"directory": func(t *testing.T, link string) {
			if err := os.Mkdir(link, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"foreign link": func(t *testing.T, link string) {
			if err := os.Symlink("/usr/bin/true", link); err != nil {
				t.Fatal(err)
			}
		},
		"foreign dangling link": func(t *testing.T, link string) {
			if err := os.Symlink("/nowhere/tool", link); err != nil {
				t.Fatal(err)
			}
		},
		"notchd outside an app": func(t *testing.T, link string) {
			if err := os.Symlink("/opt/Other.app/Contents/MacOS/notchd", link); err != nil {
				t.Fatal(err)
			}
		},
		"app executable of another name": func(t *testing.T, link string) {
			if err := os.Symlink("/Applications/Notchd.app/Contents/MacOS/other", link); err != nil {
				t.Fatal(err)
			}
		},
	}
	for name, plant := range cases {
		t.Run(name, func(t *testing.T) {
			home, link, bundle := linkFixture(t)
			prepareDir(t, home)
			plant(t, link)
			before, _ := os.Lstat(link)
			beforeTarget, _ := os.Readlink(link)

			_, err := ensureLink(bundle)
			if err == nil || !strings.Contains(err.Error(), "left alone") {
				t.Fatalf("ensureLink err = %v; want a refusal", err)
			}
			after, aerr := os.Lstat(link)
			if aerr != nil || after.Mode() != before.Mode() {
				t.Fatalf("what was there changed: %v %v", after, aerr)
			}
			if got, _ := os.Readlink(link); got != beforeTarget {
				t.Errorf("link target changed to %q", got)
			}
		})
	}
}

// TestEnsureLinkSyscallFailures forces each file system call to fail in turn:
// the error is returned, and no temporary link is left behind.
func TestEnsureLinkSyscallFailures(t *testing.T) {
	boom := errors.New("boom")
	oldMk, oldRl, oldSy, oldRn := mkdirAll, readlink, symlink, rename
	t.Cleanup(func() { mkdirAll, readlink, symlink, rename = oldMk, oldRl, oldSy, oldRn })

	cases := map[string]struct {
		stale bool // a stale Notchd link is planted first, so readlink is reached
		force func()
	}{
		"mkdir":    {force: func() { mkdirAll = func(string, os.FileMode) error { return boom } }},
		"readlink": {stale: true, force: func() { readlink = func(string) (string, error) { return "", boom } }},
		"symlink":  {force: func() { symlink = func(string, string) error { return boom } }},
		"rename":   {force: func() { rename = func(string, string) error { return boom } }},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			mkdirAll, readlink, symlink, rename = oldMk, oldRl, oldSy, oldRn
			home, link, bundle := linkFixture(t)
			dir := prepareDir(t, home)
			if tc.stale {
				if err := os.Symlink("/Gone/Notchd.app/Contents/MacOS/Notchd", link); err != nil {
					t.Fatal(err)
				}
			}
			tc.force()
			if _, err := ensureLink(bundle); !errors.Is(err, boom) {
				t.Fatalf("err = %v; want boom", err)
			}
			ents, _ := os.ReadDir(dir)
			for _, e := range ents {
				if strings.HasPrefix(e.Name(), ".notchd.tmp") {
					t.Errorf("temporary link %s left behind", e.Name())
				}
			}
		})
	}
}

func TestEnsureLinkFailures(t *testing.T) {
	t.Run("no home", func(t *testing.T) {
		old := userHome
		t.Cleanup(func() { userHome = old })
		userHome = func() (string, error) { return "", errors.New("no home") }
		// The home's own error, not the relative-path refusal that an empty
		// home would also meet.
		if _, err := ensureLink("/x/Notchd.app"); err == nil || err.Error() != "no home" {
			t.Fatalf("an unknown home was not reported as such: %v", err)
		}
	})
	t.Run("relative home", func(t *testing.T) {
		// Work in an empty directory: a mutated guard must not litter the tree.
		t.Chdir(t.TempDir())
		old := userHome
		t.Cleanup(func() { userHome = old })
		userHome = func() (string, error) { return "rel", nil }
		if _, err := ensureLink("/x/Notchd.app"); err == nil {
			t.Fatal("a relative home was accepted: the link would land in the working directory")
		}
		if _, err := os.Lstat(filepath.Join("rel", ".local")); err == nil {
			t.Fatal("a relative home was written to")
		}
	})
	t.Run("home is a file", func(t *testing.T) {
		f := filepath.Join(t.TempDir(), "file")
		if err := os.WriteFile(f, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Setenv("HOME", f)
		if _, err := ensureLink("/x/Notchd.app"); err == nil {
			t.Fatal("a home that is a file was not reported")
		}
	})
	t.Run("unreadable bin directory", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads anything")
		}
		home, _, bundle := linkFixture(t)
		dir := prepareDir(t, home)
		if err := os.Chmod(dir, 0o555); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if _, err := ensureLink(bundle); err == nil {
			t.Fatal("a read-only ~/.local/bin was not reported")
		}
	})
	t.Run("lstat refused", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads anything")
		}
		home, _, bundle := linkFixture(t)
		dir := prepareDir(t, home)
		if err := os.Chmod(dir, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
		if _, err := ensureLink(bundle); err == nil {
			t.Fatal("an unsearchable ~/.local/bin was not reported")
		}
	})
}
