package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/go-macos/notchd/gen/notchd/v1/notchdv1connect"
)

// MaxConns bounds the connections the daemon holds open at once; each live
// session holds one (its Events stream), and core.Config.MaxSessions is lower.
const MaxConns = 64

// chmod and remove are seams: the failures they report cannot be provoked on a
// directory and a socket the daemon just made itself.
var (
	chmod  = os.Chmod
	remove = os.Remove
)

// ErrRunning means another daemon answers on the socket.
var ErrRunning = errors.New("notchd is already running on this socket")

// SocketPath is where the daemon listens: notchd/notchd.sock under the user's
// config directory (os.UserConfigDir: ~/Library/Application Support on macOS).
func SocketPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "notchd", "notchd.sock"), nil
}

// Listen creates the socket at path: its directory 0700, the socket 0600, a
// stale socket from a dead daemon replaced, a live one refused.
func Listen(path string) (net.Listener, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if err := chmod(dir, 0o700); err != nil {
		return nil, err
	}
	if c, err := net.DialTimeout("unix", path, time.Second); err == nil {
		_ = c.Close()
		return nil, fmt.Errorf("%w: %s", ErrRunning, path)
	}
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("%s exists and is not a socket", path)
		}
		if err := remove(path); err != nil {
			return nil, err
		}
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := chmod(path, 0o600); err != nil {
		_ = l.Close()
		return nil, err
	}
	return &limited{Listener: l, sem: make(chan struct{}, MaxConns)}, nil
}

// limited caps the number of open connections: a connection beyond the cap is
// closed at once, so a flood of clients cannot exhaust file descriptors.
type limited struct {
	net.Listener
	sem chan struct{}
}

type limitedConn struct {
	net.Conn
	once sync.Once
	sem  chan struct{}
}

func (c *limitedConn) Close() error {
	c.once.Do(func() { <-c.sem })
	return c.Conn.Close()
}

func (l *limited) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		select {
		case l.sem <- struct{}{}:
			return &limitedConn{Conn: c, sem: l.sem}, nil
		default:
			_ = c.Close()
		}
	}
}

// Handler is the HTTP handler: the service behind the same-user check.
func Handler(s *Service) http.Handler {
	path, h := notchdv1connect.NewNotchdHandler(s, connect.WithReadMaxBytes(MaxRequestBytes))
	mux := http.NewServeMux()
	mux.Handle(path, sameUser(h))
	return mux
}

// Serve runs the service on l until ctx ends. Plain HTTP/1.1 (curl) and
// unencrypted HTTP/2 (gRPC clients) share the socket.
func Serve(ctx context.Context, l net.Listener, s *Service) error {
	srv := &http.Server{
		Handler:           Handler(s),
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout:       2 * time.Minute,
		MaxHeaderBytes:    16 << 10,
		ConnContext:       connContext,
	}
	srv.Protocols = new(http.Protocols)
	srv.Protocols.SetHTTP1(true)
	srv.Protocols.SetUnencryptedHTTP2(true)
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		_ = srv.Close() // streams are long-lived: do not wait for them
	}()
	err := srv.Serve(l)
	cancel()
	<-done
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
