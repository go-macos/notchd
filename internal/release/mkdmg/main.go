// Command mkdmg packages a cross-compiled notchd executable as Notchd.app
// inside a drag-to-install disk image, and writes the image's SHA-256 beside
// it. Everything is pure Go, so a Linux CI job produces it; the image is a
// function of its inputs (executable, version), which main_test.go proves
// by building twice.
//
//	mkdmg --exe notchd-arm64 --version v0.2.0 --out dist/Notchd-v0.2.0-arm64.dmg
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/appbundle"
	"github.com/go-macos/appdmg"
	"github.com/go-macos/apppkg"
)

const (
	appName    = "Notchd"
	exeName    = "notchd"
	identifier = "io.github.go-macos.notchd"
)

// epoch is the modification time given to everything on the volume, so two
// builds of the same inputs do not differ by the clock.
var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

var osExit = os.Exit

// buildBundle assembles Notchd.app; a seam, so a test can read the Spec.
var buildBundle = appbundle.Build

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "mkdmg:", err)
		osExit(1)
	}
}

// RootCmd is the command, driven by tests through SetArgs.
func RootCmd() *cobra.Command {
	var exe, version, out string
	cmd := &cobra.Command{
		Use:           "mkdmg --exe FILE --version V --out FILE.dmg",
		Short:         "Package a notchd executable as Notchd.app in a .dmg",
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sum, err := build(exe, version, out)
			if err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "%s  %s\n", sum, filepath.Base(out))
			return nil
		},
	}
	f := cmd.Flags()
	f.StringVar(&exe, "exe", "", "the built darwin executable (required)")
	f.StringVar(&version, "version", "", "the version, for example v0.2.0 (required)")
	f.StringVar(&out, "out", "", "the .dmg to write (required); <out>.sha256 is written beside it")
	return cmd
}

// sequence runs the steps in order and returns the first error: the one place
// a failure of the build is turned into an early return.
func sequence(steps ...func() error) error {
	for _, s := range steps {
		if err := s(); err != nil {
			return err
		}
	}
	return nil
}

// build writes the image and its checksum file and returns the checksum.
func build(exe, version, out string) (string, error) {
	switch {
	case exe == "":
		return "", errors.New("--exe is required")
	case version == "":
		return "", errors.New("--version is required")
	case !strings.HasSuffix(out, ".dmg"):
		return "", errors.New("--out is required and must end in .dmg")
	}
	var (
		outAbs, work, sum string
		icon, bg          []byte
		bundle            appbundle.Bundle
	)
	bgPath := func() string { return filepath.Join(work, "background.png") }
	volIcon := func() string { return filepath.Join(work, "volume.icns") }

	// RemoveAll of the empty path, when no work directory was made, is a no-op.
	defer func() { _ = os.RemoveAll(work) }()
	err := sequence(
		func() error { _, err := os.Stat(exe); return err },
		func() (err error) { outAbs, err = filepath.Abs(out); return },
		func() error { return os.MkdirAll(filepath.Dir(outAbs), 0o755) },
		// The work directory sits beside the output, in the caller's tree.
		func() (err error) { work, err = os.MkdirTemp(filepath.Dir(outAbs), ".mkdmg-"); return },
		func() (err error) { icon, err = icns(); return },
		func() (err error) {
			bundle, err = buildBundle(appbundle.Spec{
				Dir:  work,
				Name: appName,
				// The Finder says Notchd; the command line says notchd.
				ExecutableName: exeName,
				Identifier:     identifier,
				Version:        strings.TrimPrefix(version, "v"),
				Executable:     exe,
				Accessory:      true,
				Icon:           icon,
			})
			return
		},
		func() (err error) { bg, err = backgroundPNG(); return },
		func() error { return os.WriteFile(bgPath(), bg, 0o644) },
		func() error { return os.WriteFile(volIcon(), icon, 0o644) },
		func() error { return stamp(bundle.Path) },
		func() error { return stampFiles(bgPath(), volIcon()) },
		func() error { return removeIfExists(outAbs) },
		func() error {
			return appdmg.Build(appdmg.Spec{
				Output:     outAbs,
				VolumeName: appName,
				App:        bundle.Path,
				Background: bgPath(),
				VolumeIcon: volIcon(),
				Positions: map[string]appdmg.Point{
					appName + ".app": {X: appX, Y: appY},
					"Applications":   {X: linkX, Y: linkY},
				},
				ApplicationsLink: true,
				Time:             epoch,
			})
		},
		func() (err error) { sum, err = writeSum(outAbs); return },
		// The same app as a .pkg for the Installer: unsigned, no scripts,
		// installs into /Applications by default (admin password); the
		// Installer's "Install for me only" choice gives ~/Applications.
		func() error {
			return apppkg.Build(apppkg.Spec{
				Output:     pkgPath(outAbs),
				App:        bundle.Path,
				Title:      appName,
				Identifier: identifier,
				Version:    strings.TrimPrefix(version, "v"),
			})
		},
		func() error { _, err := writeSum(pkgPath(outAbs)); return err },
	)
	return sum, err
}

// pkgPath is the .pkg written beside the .dmg: Notchd-v1-arm64.dmg gives
// Notchd-v1-arm64.pkg.
func pkgPath(dmg string) string { return strings.TrimSuffix(dmg, ".dmg") + ".pkg" }

// writeSum writes <path>.sha256 and returns the checksum.
func writeSum(path string) (string, error) {
	sum, err := sha256File(path)
	if err != nil {
		return "", err
	}
	line := sum + "  " + filepath.Base(path) + "\n"
	return sum, os.WriteFile(path+".sha256", []byte(line), 0o644)
}

// icns packs the drawn icon at the sizes the system asks for.
func icns() ([]byte, error) {
	var pngs [][]byte
	for _, s := range []int{16, 32, 64, 128, 256, 512} {
		p, err := iconPNG(s)
		if err != nil {
			return nil, err
		}
		pngs = append(pngs, p)
	}
	return appbundle.ICNS(pngs...)
}

// stamp gives every file under dir the same modification time.
func stamp(dir string) error {
	return filepath.WalkDir(dir, func(p string, _ fs.DirEntry, err error) error {
		return errors.Join(err, os.Chtimes(p, epoch, epoch))
	})
}

// stampFiles gives each named file the epoch.
func stampFiles(paths ...string) error {
	var errs []error
	for _, p := range paths {
		errs = append(errs, os.Chtimes(p, epoch, epoch))
	}
	return errors.Join(errs...)
}

// removeIfExists removes p; a path that is already absent is not an error.
func removeIfExists(p string) error {
	err := os.Remove(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func sha256File(p string) (string, error) {
	b, err := os.ReadFile(p)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), err
}
