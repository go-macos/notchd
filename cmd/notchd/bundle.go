package main

import (
	"errors"
	"fmt"
	"os"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/appbundle"
	"github.com/go-macos/servicemanagement"
)

// Identifier is the bundle identifier of notchd.app.
const Identifier = "io.github.go-macos.notchd"

// Seams over the process and over SMAppService, replaced by tests.
var (
	executable = os.Executable
	mainApp    = func() loginService { return servicemanagement.MainApp() }
	// runningBundle says whether this process is the executable of a .app.
	runningBundle = appbundle.Running
)

// loginService is the part of servicemanagement.Service that login drives.
type loginService interface {
	Register() error
	Unregister() error
	Status() (servicemanagement.Status, error)
}

func bundleCmd() *cobra.Command {
	var dir string
	c := &cobra.Command{
		Use:   "bundle",
		Short: "Assemble notchd.app (no Dock tile) around this executable",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			exe, err := executable()
			if err != nil {
				return err
			}
			b, err := appbundle.Build(appbundle.Spec{
				Dir: dir, Name: "notchd", Identifier: Identifier,
				Version: Version, Executable: exe, Accessory: true,
			})
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.OutOrStdout(), b.Path)
			return nil
		},
	}
	c.Flags().StringVar(&dir, "dir", ".", "directory to write notchd.app into")
	return c
}

func loginCmd() *cobra.Command {
	var off bool
	c := &cobra.Command{
		Use:   "login",
		Short: "Start notchd.app at login (run it from inside the bundle)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			svc := mainApp()
			out := cmd.OutOrStdout()
			if off {
				// Both, whatever the other one says: the next launch must not
				// register again what could not be unregistered now.
				return errors.Join(setLoginOff(true), svc.Unregister())
			}
			if err := svc.Register(); err != nil {
				return err
			}
			if err := setLoginOff(false); err != nil {
				return err
			}
			st, err := svc.Status()
			if err != nil {
				return err
			}
			fmt.Fprintln(out, st)
			if a := st.Advice(); a != "" {
				fmt.Fprintln(out, a)
			}
			return nil
		},
	}
	c.Flags().BoolVar(&off, "off", false, "remove the login registration, and do not make it again at the next launch")
	return c
}
