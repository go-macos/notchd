// Command mkdmg packages a cross-compiled notchd executable as Notchd.app
// inside a drag-to-install disk image, and writes the image's SHA-256 beside
// it. Everything is pure Go, so a Linux CI job produces it; the image is a
// function of its inputs (executable, version), which release_test.go proves
// by building twice.
//
//	mkdmg --exe notchd-arm64 --version v0.2.0 --out dist/Notchd-v0.2.0-arm64.dmg
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/appbundle"
	"github.com/go-macos/appdmg"
)

const (
	appName    = "Notchd"
	identifier = "io.github.go-macos.notchd"
)

// epoch is the modification time given to everything on the volume, so two
// builds of the same inputs do not differ by the clock.
var epoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

var osExit = os.Exit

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
	if _, err := os.Stat(exe); err != nil {
		return "", err
	}
	outAbs, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(outAbs), 0o755); err != nil {
		return "", err
	}
	// The work directory sits beside the output, in the caller's tree.
	work, err := os.MkdirTemp(filepath.Dir(outAbs), ".mkdmg-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(work)

	icon, err := icns()
	if err != nil {
		return "", err
	}
	bundle, err := appbundle.Build(appbundle.Spec{
		Dir:        work,
		Name:       appName,
		Identifier: identifier,
		Version:    strings.TrimPrefix(version, "v"),
		Executable: exe,
		Accessory:  true,
		Icon:       icon,
	})
	if err != nil {
		return "", err
	}

	bg, err := backgroundPNG()
	if err != nil {
		return "", err
	}
	bgPath := filepath.Join(work, "background.png")
	if err := os.WriteFile(bgPath, bg, 0o644); err != nil {
		return "", err
	}
	volIcon := filepath.Join(work, "volume.icns")
	if err := os.WriteFile(volIcon, icon, 0o644); err != nil {
		return "", err
	}
	if err := stamp(bundle.Path); err != nil {
		return "", err
	}
	_ = os.Chtimes(bgPath, epoch, epoch)
	_ = os.Chtimes(volIcon, epoch, epoch)

	if err := os.Remove(outAbs); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	err = appdmg.Build(appdmg.Spec{
		Output:     outAbs,
		VolumeName: appName,
		App:        bundle.Path,
		Background: bgPath,
		VolumeIcon: volIcon,
		Positions: map[string]appdmg.Point{
			appName + ".app": {X: appX, Y: appY},
			"Applications":   {X: linkX, Y: linkY},
		},
		ApplicationsLink: true,
		Time:             epoch,
	})
	if err != nil {
		return "", err
	}
	sum, err := sha256File(outAbs)
	if err != nil {
		return "", err
	}
	line := sum + "  " + filepath.Base(outAbs) + "\n"
	if err := os.WriteFile(outAbs+".sha256", []byte(line), 0o644); err != nil {
		return "", err
	}
	return sum, nil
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
		if err != nil {
			return err
		}
		return os.Chtimes(p, epoch, epoch)
	})
}

func sha256File(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
