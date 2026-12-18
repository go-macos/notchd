package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// userHome is a seam over the one call that can fail for reasons of the
// machine.
var userHome = os.UserHomeDir

// Seams over the file system calls whose failure is a matter of the machine,
// replaced by tests.
var (
	mkdirAll = os.MkdirAll
	readlink = os.Readlink
	symlink  = os.Symlink
	rename   = os.Rename
)

// linkResult says what ensureLink did, for the log line.
type linkResult string

const (
	linkCreated   linkResult = "created"
	linkCurrent   linkResult = "already correct"
	linkRepointed linkResult = "repointed"
)

// exeName is the executable inside the bundle, and the name of the link.
const exeName = "notchd"

// ensureLink makes ~/.local/bin/notchd a symbolic link to the executable of
// the bundle at bundlePath, so `notchd ctl ...` works from a shell.
//
// It is conservative about what it replaces. A link that already points at a
// Notchd executable (an older install, even one that has since been deleted) is
// repointed; a regular file, a directory, or a link to anything else belongs to
// somebody else and is left alone, with an error that says so.
func ensureLink(bundlePath string) (linkResult, error) {
	home, err := userHome()
	if err != nil {
		return "", err
	}
	if !filepath.IsAbs(home) {
		return "", fmt.Errorf("home %q is not an absolute path", home)
	}
	dir := filepath.Join(home, ".local", "bin")
	link := filepath.Join(dir, exeName)
	target := filepath.Join(bundlePath, "Contents", "MacOS", exeName)

	if err := mkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	result := linkCreated
	fi, err := os.Lstat(link)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return "", err
	case fi.Mode()&fs.ModeSymlink == 0:
		return "", fmt.Errorf("%s is not a link; left alone", link)
	default:
		old, err := readlink(link)
		if err != nil {
			return "", err
		}
		if !filepath.IsAbs(old) {
			old = filepath.Join(dir, old)
		}
		if old == target {
			return linkCurrent, nil
		}
		if !isNotchdExecutable(old) {
			return "", fmt.Errorf("%s points at %s, which is not a Notchd executable; left alone", link, old)
		}
		result = linkRepointed
	}

	// Atomic: build the new link beside the old one, then rename over it, so
	// there is no moment with no link and no half-written one.
	tmp := filepath.Join(dir, fmt.Sprintf(".%s.tmp-%d", exeName, os.Getpid()))
	_ = os.Remove(tmp)
	if err := symlink(target, tmp); err != nil {
		return "", err
	}
	if err := rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return "", err
	}
	return result, nil
}

// isNotchdExecutable reports whether path names the executable of a
// Notchd.app, in either capitalisation (v0.2.0 shipped it as "Notchd").
func isNotchdExecutable(path string) bool {
	d, base := filepath.Split(path)
	if !strings.EqualFold(base, exeName) {
		return false
	}
	return strings.HasSuffix(strings.ToLower(filepath.Clean(d)),
		strings.ToLower(filepath.Join("Notchd.app", "Contents", "MacOS")))
}
