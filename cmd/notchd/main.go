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
			// First launch registers the login item; a failure (an unsigned
			// build refused, or approval pending) must not stop the daemon.
			svc := mainApp()
			if err := svc.Register(); err != nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "notchd: login item:", err)
			} else if st, err := svc.Status(); err == nil {
				fmt.Fprintln(cmd.ErrOrStderr(), "notchd: login item:", st)
			}
			return runDaemon(cmd, "", "", "", false)
		},
	}
	root.AddCommand(startCmd(), ctlCmd(), earsCmd(), bundleCmd(), loginCmd())
	return root
}

func main() {
	if err := RootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "notchd:", err)
		osExit(1)
	}
}
