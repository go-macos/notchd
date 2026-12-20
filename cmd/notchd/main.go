// Command notchd is the daemon that alone owns the MacBook notch, and the
// client commands that talk to it over a Unix socket.
//
//	notchd start             run the daemon (inside notchd.app)
//	notchd ctl ear|menu|notify|ping
//	notchd ears fold|unfold|toggle|status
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
		Args:          cobra.NoArgs,
		// Launched with no arguments: from Finder, from the login item, or by
		// hand. Inside notchd.app that is "run the daemon"; anywhere else it is
		// the help, because a bare executable has no login registration to make.
		RunE: func(cmd *cobra.Command, _ []string) error {
			b, ok := runningBundle()
			if !ok {
				return cmd.Help()
			}
			// The command line: ~/.local/bin/notchd -> this bundle's
			// executable. Never fatal, never overwrites what is not ours.
			if r, err := ensureLink(b.Path); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "notchd: command link:", err)
			} else {
				fmt.Fprintln(cmd.ErrOrStderr(), "notchd: command link:", r)
			}
			// Each launch registers the login item, unless the person said no;
			// a failure (an unsigned build refused, or approval pending) must
			// not stop the daemon.
			fmt.Fprintln(cmd.ErrOrStderr(), "notchd: login item:", registerAtLaunch(b.Path))
			return runDaemon(cmd, "", "", "", false)
		},
	}
	root.AddCommand(startCmd(), ctlCmd(), earsCmd(), bundleCmd(), loginCmd())
	return root
}

// registerAtLaunch registers the bundle at bundlePath as a login item and says
// what came of it. A copy that runs from a temporary place is not registered:
// the next login could not start it. Nor is anything registered after `notchd
// login --off`, or when it cannot be told whether that was asked.
func registerAtLaunch(bundlePath string) string {
	if isTemporaryLocation(bundlePath) {
		return fmt.Sprintf("%s is not an installed copy (a mounted volume or a translocated app); not registered. Install it in Applications or, if it lives on an external disk for good, run its `notchd login`", bundlePath)
	}
	off, err := loginIsOff()
	if err != nil {
		return "not registered: cannot tell whether it was turned off: " + err.Error()
	}
	if off {
		return "turned off with `notchd login --off`; not registering it. `notchd login` turns it on again"
	}
	svc := mainApp()
	if err := svc.Register(); err != nil {
		return err.Error()
	}
	st, err := svc.Status()
	if err != nil {
		return "registered; its status cannot be read: " + err.Error()
	}
	return st.String()
}

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "notchd:", err)
		osExit(1)
	}
}
