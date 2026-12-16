// Command notchd is the daemon that alone owns the MacBook notch, and the
// client commands that talk to it over a Unix socket.
//
//	notchd start             run the daemon (inside notchd.app)
//	notchd ctl ear|menu|notify|ping
//	notchd bundle            assemble notchd.app
//	notchd login             start notchd.app at login
package main

import (
	"fmt"
	"os"

	"github.com/go-hamadryad/hamadryad/cobra"
)

// osExit is replaceable so tests can observe the exit status.
var osExit = os.Exit

// Version is set at build time with -ldflags "-X main.Version=...".
var Version = "dev"

// RootCmd returns the command tree.
func RootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "notchd",
		Short:         "The daemon that owns the MacBook notch",
		Version:       Version,
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	root.AddCommand(startCmd(), ctlCmd(), bundleCmd(), loginCmd())
	return root
}

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "notchd:", err)
		osExit(1)
	}
}
