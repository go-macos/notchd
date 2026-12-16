//go:build darwin

package main

import (
	"os"
	"runtime"

	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/notchd/internal/display"
	"github.com/go-macos/objc"
)

func init() { runtime.LockOSThread() }

// accessory: no Dock tile, no application menu.
const accessory = 1

// runDisplay owns the main thread with an AppKit loop and runs fn on a
// goroutine, as the panel's main-thread hops need. fn's verdict ends the
// process, since an accessory application with nothing on screen receives no
// event that would stop the loop.
func runDisplay(fn func(core.Display) error) error {
	objc.App()
	go func() {
		d, err := display.Open()
		if err == nil {
			err = fn(d)
			_ = d.Close()
		}
		if err != nil {
			os.Stderr.WriteString("notchd: " + err.Error() + "\n")
			osExit(1)
		}
		osExit(0)
	}()
	objc.RunApp(accessory)
	return nil
}
