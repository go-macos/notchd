package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"time"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/notchd/client"
)

// queueGrace is how long past its own timeout a menu may wait behind others.
const queueGrace = 90 * time.Second

// session dials the daemon and registers one session named app. Closing it
// removes everything the session shows.
// An empty socket means the default path, which Dial resolves itself.
func session(ctx context.Context, socket, app string) (*client.Session, error) {
	c, err := client.Dial(socket)
	if err != nil {
		return nil, err
	}
	return c.Register(ctx, app, client.Icon{})
}

// withSession runs fn inside one session and closes it afterwards.
func withSession(cmd *cobra.Command, socket, app string, fn func(*client.Session) error) error {
	s, err := session(cmd.Context(), socket, app)
	if err != nil {
		return err
	}
	defer s.Close()
	return fn(s)
}

// hold keeps the session alive for d, or until interrupted, then returns.
func hold(ctx context.Context, d time.Duration) {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt)
	defer stop()
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

func ctlCmd() *cobra.Command {
	var socket, app string
	ctl := &cobra.Command{Use: "ctl", Short: "Drive a running daemon (manual tests)"}
	ctl.PersistentFlags().StringVar(&socket, "socket", "", "socket path (default: under the user config directory)")
	ctl.PersistentFlags().StringVar(&app, "app", "notchd-ctl", "application name to register")

	var side, symbol, text, badge string
	var holdFor time.Duration
	ear := &cobra.Command{
		Use:   "ear",
		Short: "Show an ear until --hold elapses or the process is interrupted",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			sd := client.Left
			switch side {
			case "left":
			case "right":
				sd = client.Right
			default:
				return fmt.Errorf("--side must be left or right, not %q", side)
			}
			return withSession(cmd, socket, app, func(s *client.Session) error {
				if err := s.SetEar(cmd.Context(), sd, client.Ear{Icon: client.Symbol(symbol), Text: text, Badge: badge}); err != nil {
					return err
				}
				hold(cmd.Context(), holdFor)
				return nil
			})
		},
	}
	ear.Flags().StringVar(&side, "side", "left", "left or right")
	ear.Flags().StringVar(&symbol, "symbol", "", "SF Symbol name")
	ear.Flags().StringVar(&text, "text", "", "ear text")
	ear.Flags().StringVar(&badge, "badge", "", "ear badge")
	ear.Flags().DurationVar(&holdFor, "hold", time.Minute, "how long the ear stays")

	var menuTimeout time.Duration
	menu := &cobra.Command{
		Use:   "menu LABEL...",
		Short: "Show a menu of the labels and print the chosen one",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			items := make([]client.MenuItem, len(args))
			for i, a := range args {
				items[i] = client.MenuItem{ID: fmt.Sprint(i), Label: a}
			}
			return withSession(cmd, socket, app, func(s *client.Session) error {
				if _, err := s.ShowMenu(cmd.Context(), items, menuTimeout); err != nil {
					return err
				}
				// The answer arrives on the event stream, not in the response.
				wait := time.After(menuTimeout + queueGrace)
				for {
					select {
					case ev, ok := <-s.Events():
						if !ok {
							return errors.New("the event stream ended before the menu was answered")
						}
						switch ev.Kind {
						case client.MenuSelected:
							fmt.Fprintln(cmd.OutOrStdout(), strings.Join(ev.Path, "/"))
							return nil
						case client.Dismissed:
							fmt.Fprintln(cmd.OutOrStdout(), "dismissed")
							return nil
						}
					case <-wait:
						return errors.New("no answer to the menu")
					case <-cmd.Context().Done():
						return cmd.Context().Err()
					}
				}
			})
		},
	}
	menu.Flags().DurationVar(&menuTimeout, "timeout", 30*time.Second, "how long the menu waits")

	var dur time.Duration
	var progress float64
	notify := &cobra.Command{
		Use:   "notify TEXT",
		Short: "Queue a notification",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			n := client.Notification{Text: args[0], Duration: dur}
			if cmd.Flags().Changed("progress") {
				n.Progress = &progress
			}
			return withSession(cmd, socket, app, func(s *client.Session) error {
				if _, err := s.Notify(cmd.Context(), n); err != nil {
					return err
				}
				hold(cmd.Context(), dur)
				return nil
			})
		},
	}
	notify.Flags().DurationVar(&dur, "duration", 4*time.Second, "how long it shows")
	notify.Flags().Float64Var(&progress, "progress", 0, "progress bar fraction, 0..1")

	ping := &cobra.Command{
		Use:   "ping",
		Short: "Register and close a session: succeeds when the daemon answers",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return withSession(cmd, socket, app, func(*client.Session) error {
				fmt.Fprintln(cmd.OutOrStdout(), "ok")
				return nil
			})
		},
	}
	ctl.AddCommand(ear, menu, notify, ping)
	return ctl
}
