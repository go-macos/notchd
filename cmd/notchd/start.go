package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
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
	var socket, prios, conf string
	var trace bool
	c := &cobra.Command{
		Use:   "start",
		Short: "Run the daemon: own the notch and serve the socket",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return runDaemon(cmd, socket, prios, conf, trace)
		},
	}
	c.Flags().StringVar(&conf, "config", "", "config file, HCL (default: $NOTCHD_CONFIG, else go-macos/notchd.hcl under the user config directory)")
	c.Flags().StringVar(&socket, "socket", "", "socket path (default: under the user config directory)")
	c.Flags().StringVar(&prios, "priorities", "", "JSON file {\"app\": priority} for ear arbitration")
	c.Flags().BoolVar(&trace, "trace", false, "log every session and display call to stderr")
	return c
}

// runDaemon loads the priorities and the config, resolves the socket and runs
// the daemon on the display loop. An empty socket is the default one, an empty
// conf is the default config file. The ears start as they were left, and every
// change is saved.
func runDaemon(cmd *cobra.Command, socket, prios, conf string, trace bool) error {
	p, err := loadPriorities(prios)
	if err != nil {
		return err
	}
	dir, err := stateDir()
	if err != nil {
		return err
	}
	if conf == "" {
		if conf, err = configPath(); err != nil {
			return err
		}
		if err := refuseLegacyConfig(dir, conf); err != nil {
			return err
		}
	}
	fc, err := loadConfig(conf)
	if err != nil {
		return err
	}
	if socket == "" {
		if socket, err = server.SocketPath(); err != nil {
			return err
		}
	}
	statePath := filepath.Join(dir, "state.json")
	return runStart(func(d core.Display) error {
		cfg := core.Config{Priorities: p, EarsFolded: loadState(statePath).EarsFolded}
		w := cmd.ErrOrStderr()
		cfg.OnFold = func(folded bool) {
			if err := saveState(statePath, fileState{EarsFolded: folded}); err != nil {
				fmt.Fprintln(w, "notchd: saving the ears state:", err)
			}
		}
		if trace {
			d = traceDisplay{Display: d, w: w}
			cfg.Log = func(f string, a ...any) { fmt.Fprintf(w, "log: "+f+"\n", a...) }
		}
		rep := &server.Shortcut{}
		return serve(cmd, socket, d, cfg, rep, earsHotkey(cmd, fc, rep))
	})
}

// serve runs the service on socket until SIGINT or SIGTERM. Each step is run
// once the arbiter exists, and the function it returns once the service ends.
func serve(cmd *cobra.Command, socket string, d core.Display, cfg core.Config, rep *server.Shortcut, steps ...func(*core.Arbiter) func()) error {
	l, err := server.Listen(socket)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	a := core.New(d, cfg)
	for _, step := range steps {
		defer step(a)()
	}
	fmt.Fprintln(cmd.ErrOrStderr(), "notchd: listening on", socket)
	// Serve returns nil when ctx ends.
	return server.Serve(ctx, l, &server.Service{A: a, Shortcut: rep})
}
