package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/go-macos/notchd/gen/notchd/v1"
	"github.com/go-macos/notchd/internal/core"
)

func TestToIcon(t *testing.T) {
	if got := toIcon(nil); got.PNG != nil || got.Symbol != "" {
		t.Fatalf("nil icon: %+v", got)
	}
	got := toIcon(&notchdv1.Icon{Symbol: "bell", Png: []byte{1, 2}})
	if got.Symbol != "bell" || len(got.PNG) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestSameUser(t *testing.T) {
	h := sameUser(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	serve := func(ctx context.Context) int {
		req := httptest.NewRequest("POST", "/", nil).WithContext(ctx)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		return w.Code
	}
	if c := serve(context.Background()); c != http.StatusForbidden {
		t.Fatalf("no peer: %d", c)
	}
	other := context.WithValue(context.Background(), peerKey{}, core.Peer{UID: os.Getuid() + 1})
	if c := serve(other); c != http.StatusForbidden {
		t.Fatalf("other uid: %d", c)
	}
	mine := context.WithValue(context.Background(), peerKey{}, core.Peer{UID: os.Getuid()})
	if c := serve(mine); c != http.StatusNoContent {
		t.Fatalf("same uid: %d", c)
	}
}

// pair returns the two ends of a connected unix stream.
func pair(t *testing.T) (client, server *net.UnixConn) {
	t.Helper()
	dir, err := os.MkdirTemp("", "nd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	l, err := net.ListenUnix("unix", &net.UnixAddr{Name: filepath.Join(dir, "p.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	acc := make(chan *net.UnixConn, 1)
	go func() { c, _ := l.AcceptUnix(); acc <- c }()
	client, err = net.DialUnix("unix", nil, &net.UnixAddr{Name: filepath.Join(dir, "p.sock"), Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	server = <-acc
	t.Cleanup(func() { client.Close(); server.Close() })
	return client, server
}

func TestConnContextReadsThePeerThroughTheLimiter(t *testing.T) {
	_, srv := pair(t)
	for name, c := range map[string]net.Conn{"bare": srv, "limited": &limitedConn{Conn: srv}} {
		p, ok := PeerFrom(connContext(context.Background(), c))
		if !ok || p.UID != os.Getuid() || p.PID != os.Getpid() {
			t.Fatalf("%s: %+v %v (want uid %d pid %d)", name, p, ok, os.Getuid(), os.Getpid())
		}
	}
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, ok := PeerFrom(connContext(context.Background(), a)); ok {
		t.Fatal("a pipe has no peer credentials")
	}
}

func TestPeerOfFailures(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	defer b.Close()
	if _, err := peerOf(a); err == nil || !strings.Contains(err.Error(), "not a unix") {
		t.Fatalf("pipe: %v", err)
	}
	if _, err := peerOf(&net.UnixConn{}); err == nil {
		t.Fatal("nil connection accepted")
	}
	cl, _ := pair(t)
	cl.Close()
	if _, err := peerOf(cl); err == nil {
		t.Fatal("closed connection accepted")
	}
	// An unconnected datagram socket has no peer: darwin answers ENOTCONN.
	// Linux reports the credentials of the process that bound it instead
	// (measured on the CI runner), so the case exists on darwin only.
	if runtime.GOOS != "darwin" {
		return
	}
	dir, err := os.MkdirTemp("", "nd")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(dir)
	dg, err := net.ListenUnixgram("unixgram", &net.UnixAddr{Name: filepath.Join(dir, "d.sock"), Net: "unixgram"})
	if err != nil {
		t.Fatal(err)
	}
	defer dg.Close()
	_, err = peerOf(dg)
	var oe *net.OpError
	if !errors.As(err, &oe) || oe.Op != "peercred" {
		t.Fatalf("unconnected socket: %v", err)
	}
}

func TestListenFailures(t *testing.T) {
	dir := shortDirInternal(t)
	file := filepath.Join(dir, "f")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	// With chmod neutralised, MkdirAll's own failure is the only thing that
	// can refuse a directory under a regular file.
	noop := chmod
	chmod = func(string, os.FileMode) error { return nil }
	_, err := Listen(filepath.Join(file, "sub", "n.sock"))
	var pe *os.PathError
	if !errors.As(err, &pe) || pe.Op != "mkdir" {
		t.Fatalf("a directory under a regular file: want the mkdir error, got %v", err)
	}
	chmod = noop
	long := filepath.Join(dir, strings.Repeat("x", 200), "n.sock")
	if _, err := Listen(long); err == nil {
		t.Fatal("an over-long socket path was accepted")
	}

	boom := errors.New("boom")
	saved := chmod
	defer func() { chmod = saved }()
	adir := filepath.Join(dir, "a")
	chmod = func(p string, m os.FileMode) error {
		if p == adir {
			return boom
		}
		return saved(p, m)
	}
	if _, err := Listen(filepath.Join(adir, "n.sock")); !errors.Is(err, boom) {
		t.Fatalf("directory chmod failure: %v", err)
	}
	// The socket's own chmod fails: the listener must not be left open.
	n := 0
	chmod = func(p string, m os.FileMode) error {
		n++
		if n == 2 {
			return boom
		}
		return saved(p, m)
	}
	p := filepath.Join(dir, "b", "n.sock")
	if _, err := Listen(p); !errors.Is(err, boom) {
		t.Fatalf("socket chmod failure: %v", err)
	}
	chmod = saved
	// The listener was closed, so the address is free again.
	l, err := Listen(p)
	if err != nil {
		t.Fatalf("after a failed chmod: %v", err)
	}
	l.Close()

	// A stale socket (left behind by a crash: no unlink on close) that cannot
	// be removed is an error, not a silent reuse.
	ul, err := net.ListenUnix("unix", &net.UnixAddr{Name: p, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	ul.SetUnlinkOnClose(false)
	ul.Close()
	savedRm := remove
	defer func() { remove = savedRm }()
	remove = func(string) error { return boom }
	if _, err := Listen(p); !errors.Is(err, boom) {
		t.Fatalf("remove failure: %v", err)
	}
}

func TestPumpStopsOnASendFailure(t *testing.T) {
	boom := errors.New("boom")
	ch := make(chan core.Event, 1)
	// Bounded: a pump that ignores the failure waits for events forever, and
	// that must read as a failed assertion, not a hang.
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// The Attached event itself fails to go out.
	if err := pump(ctx, ch, func(*notchdv1.Event) error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("attached: %v", err)
	}
	// A later event fails: the stream ends with that error.
	n := 0
	ch <- core.Event{Kind: core.EvEvicted}
	err := pump(ctx, ch, func(*notchdv1.Event) error {
		n++
		if n == 2 {
			return boom
		}
		return nil
	})
	if !errors.Is(err, boom) || n != 2 {
		t.Fatalf("event: %v after %d sends", err, n)
	}
	// A closed session ends the stream cleanly.
	close(ch)
	if err := pump(ctx, ch, func(*notchdv1.Event) error { return nil }); err != nil || ctx.Err() != nil {
		t.Fatalf("closed session: %v (context %v)", err, ctx.Err())
	}
}

func shortDirInternal(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}
