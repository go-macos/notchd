//go:build !darwin

package main

import (
	"errors"

	"github.com/go-macos/notchd/internal/core"
)

// runDisplay reports that the notch exists on macOS only.
func runDisplay(func(core.Display) error) error {
	return errors.New("the notch daemon runs on macOS only")
}
