package main

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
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
	statFile = (*os.File).Stat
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
//
// A bundle that runs from a temporary place (see isTemporaryLocation) touches
// nothing: a link to it would dangle as soon as the place goes away.
func ensureLink(bundlePath string) (linkResult, error) {
	if isTemporaryLocation(bundlePath) {
		return "", fmt.Errorf("%s is not an installed copy (a mounted volume or a translocated app); any existing link is left alone", bundlePath)
	}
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

// isNotchdExecutable reports whether path names the executable of a Notchd
// bundle, in either capitalisation (v0.2.0 shipped it as "Notchd").
//
// The identifier in the bundle's Info.plist decides, whatever the folder is
// called ("Notchd copy.app"). When the whole bundle is gone, the name Notchd.app
// is enough. A bundle that is there but cannot be identified, for want of an
// Info.plist or because of what it holds, is not ours.
func isNotchdExecutable(path string) bool {
	macos, exe := filepath.Split(filepath.Clean(path))
	contents, m := filepath.Split(filepath.Clean(macos))
	bundle, c := filepath.Split(filepath.Clean(contents))
	if !strings.EqualFold(exe, exeName) || !strings.EqualFold(m, "MacOS") || !strings.EqualFold(c, "Contents") {
		return false
	}
	bundle = filepath.Clean(bundle)
	if _, err := os.Stat(bundle); errors.Is(err, fs.ErrNotExist) {
		return strings.EqualFold(filepath.Base(bundle), "Notchd.app")
	}
	id, err := bundleIdentifier(bundle)
	return err == nil && id == Identifier
}

// maxInfoPlist bounds the Info.plist read from a bundle that may be anybody's.
const maxInfoPlist = 64 << 10

// bundleIdentifier is the CFBundleIdentifier of the bundle at path. It is an
// error when there is no bundle, or when its Info.plist is not a regular file (a
// FIFO would block the launch), is too large, or does not parse.
//
// The checks are made on the open file, not on its name, so the file cannot be
// replaced between the check and the read. O_NONBLOCK lets a FIFO open at once.
func bundleIdentifier(path string) (string, error) {
	name := filepath.Join(path, "Contents", "Info.plist")
	f, err := os.OpenFile(name, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	fi, err := statFile(f)
	if err != nil {
		return "", err
	}
	if !fi.Mode().IsRegular() {
		return "", fmt.Errorf("%s is not a regular file", name)
	}
	if fi.Size() > maxInfoPlist {
		return "", fmt.Errorf("%s is larger than %d bytes", name, maxInfoPlist)
	}
	// The section keeps the read within the size just checked.
	id, err := readIdentifier(io.NewSectionReader(f, 0, fi.Size()))
	if err != nil {
		return "", fmt.Errorf("%s: %w", name, err)
	}
	return id, nil
}

// errNoIdentifier is what readIdentifier answers for well-formed XML that is not
// a property list with a CFBundleIdentifier string.
var errNoIdentifier = errors.New("no CFBundleIdentifier string in an XML property list")

// readIdentifier is the string under the CFBundleIdentifier key of the top-level
// dictionary of an XML property list.
//
// It reads tokens rather than decoding the whole list, and knows nothing of the
// binary format: every Notchd.app ever shipped has an XML Info.plist (appbundle
// writes it), so a binary one is not ours. howett.net/plist v1.0.1 is not used
// here because a binary list of 57 bytes with a false length faults the process,
// which recover cannot catch.
func readIdentifier(r io.Reader) (string, error) {
	d := xml.NewDecoder(r)
	for _, want := range []string{"plist", "dict"} {
		el, err := nextElement(d)
		if err != nil {
			return "", err
		}
		if el == nil || el.Name.Local != want {
			return "", errNoIdentifier
		}
	}
	for {
		el, err := nextElement(d)
		if err != nil {
			return "", err
		}
		if el == nil {
			return "", errNoIdentifier
		}
		if el.Name.Local != "key" {
			if err := d.Skip(); err != nil {
				return "", fmt.Errorf("in a value: %w", err)
			}
			continue
		}
		var key string
		if err := d.DecodeElement(&key, el); err != nil {
			return "", fmt.Errorf("in a key: %w", err)
		}
		if key != "CFBundleIdentifier" {
			continue
		}
		if el, err = nextElement(d); err != nil {
			return "", err
		}
		if el == nil || el.Name.Local != "string" {
			return "", errNoIdentifier
		}
		var id string
		if err := d.DecodeElement(&id, el); err != nil {
			return "", err
		}
		return id, nil
	}
}

// nextElement is the next child of the element d is in, or nil at its end.
func nextElement(d *xml.Decoder) (*xml.StartElement, error) {
	for {
		t, err := d.Token()
		if err != nil {
			return nil, err
		}
		switch t := t.(type) {
		case xml.StartElement:
			return &t, nil
		case xml.EndElement:
			return nil, nil
		}
	}
}

// isTemporaryLocation reports whether a bundle runs from a place that goes
// away: a mounted volume (the disk image, under /Volumes), or the read-only
// copy Gatekeeper makes of a quarantined app (App Translocation, under
// /private/var/folders/.../AppTranslocation/).
func isTemporaryLocation(bundlePath string) bool {
	parts := strings.Split(filepath.ToSlash(filepath.Clean(bundlePath)), "/")
	if len(parts) > 2 && parts[0] == "" && strings.EqualFold(parts[1], "Volumes") {
		return true
	}
	for _, p := range parts {
		if strings.EqualFold(p, "AppTranslocation") {
			return true
		}
	}
	return false
}
