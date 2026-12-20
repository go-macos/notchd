package main

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/go-macos/hotkey/shortcuts"
)

// loginOffPath is <user config dir>/notchd/login-off, the file that says the
// person asked for no login item with `notchd login --off`. macOS does not keep
// that: an unregistered app and one never registered have the same status.
//
// It is a file of its own because a running daemon rewrites state.json from
// what it holds in memory, and would lose it.
func loginOffPath() (string, error) {
	dir, err := stateDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "login-off"), nil
}

// loginIsOff reports whether the person asked for no login item. An answer that
// cannot be read is an error, not a no.
func loginIsOff() (bool, error) {
	path, err := loginOffPath()
	if err != nil {
		return false, err
	}
	return shortcuts.Exists(path)
}

// setLoginOff records that the person asked for no login item, or forgets it.
func setLoginOff(off bool) error {
	path, err := loginOffPath()
	if err != nil {
		return err
	}
	if !off {
		if err := os.Remove(path); !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, nil, 0o600)
}
