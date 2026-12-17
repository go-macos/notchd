package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/go-hamadryad/hamadryad/cobra"
	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/notchd/internal/server"
)

// maxPrioritiesBytes bounds the priorities file before it is parsed.
const maxPrioritiesBytes = 64 << 10

// runStart is the platform's display loop (the AppKit loop on macOS); tests
// replace it.
var runStart = runDisplay

// loadPriorities reads {"app name": priority}. An empty path is no file.
func loadPriorities(path string) (map[string]int, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if len(b) > maxPrioritiesBytes {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, maxPrioritiesBytes)
	}
	var m map[string]int
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

func startCmd() *cobra.Command {
	var socket, prios string
	var trace bool
	c := &cobra.Command{
		Use:   "start",
		Short: "Run the daemon: own the notch and serve the socket",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDaemon(cmd, socket, prios, trace)
		},
	}
	c.Flags().StringVar(&socket, "socket", "", "socket path (default: under the user config directory)")
	c.Flags().StringVar(&prios, "priorities", "", "JSON file {\"app\": priority} for ear arbitration")
	c.Flags().BoolVar(&trace, "trace", false, "log every session and display call to stderr")
	return c
}

// runDaemon loads the priorities, resolves the socket and runs the daemon on
// the display loop. An empty socket is the default one.
func runDaemon(cmd *cobra.Command, socket, prios string, trace bool) error {
	p, err := loadPriorities(prios)
	if err != nil {
		return err
	}
	if socket == "" {
		if socket, err = server.SocketPath(); err != nil {
			return err
		}
	}
	return runStart(func(d core.Display) error {
		cfg := core.Config{Priorities: p}
		if trace {
			w := cmd.ErrOrStderr()
			d = traceDisplay{Display: d, w: w}
			cfg.Log = func(f string, a ...any) { fmt.Fprintf(w, "log: "+f+"\n", a...) }
		}
		return serve(cmd, socket, d, cfg)
	})
}

// serve runs the service on socket until SIGINT or SIGTERM.
func serve(cmd *cobra.Command, socket string, d core.Display, cfg core.Config) error {
	l, err := server.Listen(socket)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Fprintln(cmd.ErrOrStderr(), "notchd: listening on", socket)
	// Serve returns nil when ctx ends.
	return server.Serve(ctx, l, &server.Service{A: core.New(d, cfg)})
}
