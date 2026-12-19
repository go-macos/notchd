package server_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/go-macos/notchd/client"
	"github.com/go-macos/notchd/gen/notchd/v1"
	"github.com/go-macos/notchd/gen/notchd/v1/notchdv1connect"
	"github.com/go-macos/notchd/internal/core"
	"github.com/go-macos/notchd/internal/server"
)

// disp is a Display that records what the arbiter asked for.
type disp struct {
	mu          sync.Mutex
	left, right *core.EarSpec
	panel       *core.Panel
	folded      bool
	foldErr     error
}

func (d *disp) SetEars(l, r *core.EarSpec) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.left, d.right = l, r
	return nil
}
func (d *disp) Show(p core.Panel) error { d.mu.Lock(); d.panel = &p; d.mu.Unlock(); return nil }
func (d *disp) Hide() error             { d.mu.Lock(); d.panel = nil; d.mu.Unlock(); return nil }
func (d *disp) FoldEars(b bool) error   { d.mu.Lock(); d.folded = b; d.mu.Unlock(); return d.foldErr }
func (d *disp) snapshot() (l, r *core.EarSpec, p *core.Panel) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.left, d.right, d.panel
}

type rig struct {
	d    *disp
	a    *core.Arbiter
	path string
	c    *client.Client
}

// shortDir: a unix socket path is limited to ~104 bytes on macOS, which
// t.TempDir() names can exceed.
func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "nd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func newRig(t *testing.T, cfg core.Config) *rig {
	t.Helper()
	r := &rig{d: &disp{}, path: filepath.Join(shortDir(t), "s", "n.sock")}
	r.a = core.New(r.d, cfg)
	l, err := server.Listen(r.path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, l, &server.Service{A: r.a}) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("Serve: %v", err)
		}
	})
	r.c, err = client.Dial(r.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.c.Close)
	return r
}

func eventually(t *testing.T, what string, f func() bool) {
	t.Helper()
	for i := 0; i < 400; i++ {
		if f() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func next(t *testing.T, s *client.Session) client.Event {
	t.Helper()
	select {
	case e, ok := <-s.Events():
		if !ok {
			t.Fatal("events closed")
		}
		return e
	case <-time.After(5 * time.Second):
		t.Fatal("no event")
	}
	return client.Event{}
}

func TestEndToEnd(t *testing.T) {
	r := newRig(t, core.Config{})
	ctx := context.Background()
	s, err := r.c.Register(ctx, "builder", client.Symbol("hammer.fill"))
	if err != nil {
		t.Fatal(err)
	}
	if len(s.ID()) != 32 {
		t.Fatalf("session id %q", s.ID())
	}
	if err := s.SetEar(ctx, client.Left, client.Ear{Icon: client.Symbol("bolt.fill"), Text: "82%", Badge: "2"}); err != nil {
		t.Fatal(err)
	}
	l, _, _ := r.d.snapshot()
	if l == nil || l.Text != "82%" || l.Icon.Symbol != "bolt.fill" || l.Badge != "2" {
		t.Fatalf("left ear: %+v", l)
	}
	menu := []client.MenuItem{
		{ID: "go", Label: "Go", Icon: client.Symbol("play"), Submenu: []client.MenuItem{{ID: "fast", Label: "Fast"}}},
		{ID: "off", Label: "Off", Disabled: true},
	}
	pos, err := s.ShowMenu(ctx, menu, 0)
	if err != nil || pos != 0 {
		t.Fatalf("pos %d err %v", pos, err)
	}
	_, _, p := r.d.snapshot()
	if p == nil || len(p.Rows) != 2 || !p.Rows[0].More {
		t.Fatalf("panel: %+v", p)
	}
	p.Select(0)
	_, _, p = r.d.snapshot()
	p.Select(1) // row 0 is "Back", row 1 is "Fast"
	if e := next(t, s); e.Kind != client.MenuSelected || strings.Join(e.Path, "/") != "go/fast" {
		t.Fatalf("event %+v", e)
	}
	prog := 0.4
	if pos, err := s.Notify(ctx, client.Notification{Text: "copying", Subtitle: "3 of 7", Duration: time.Second, Progress: &prog}); err != nil || pos != 0 {
		t.Fatalf("notify %d %v", pos, err)
	}
	if _, _, p := r.d.snapshot(); p == nil || p.Title != "copying" || p.Fraction == nil || *p.Fraction != 0.4 {
		t.Fatalf("notification: %+v", p)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil { // idempotent
		t.Fatal(err)
	}
	l, _, p = r.d.snapshot()
	if l != nil || p != nil {
		t.Fatal("closing the session must clear what it showed")
	}
	if _, ok := <-s.Events(); ok {
		t.Fatal("events must end with the session")
	}
}

func TestEvictionEventReachesTheLoser(t *testing.T) {
	r := newRig(t, core.Config{Priorities: map[string]int{"vip": 9}, DefaultPriority: 1})
	ctx := context.Background()
	low, _ := r.c.Register(ctx, "low", client.Icon{})
	vip, _ := r.c.Register(ctx, "vip", client.Icon{})
	eventually(t, "streams attached", func() bool { return true })
	if err := low.SetEar(ctx, client.Right, client.Ear{Text: "low"}); err != nil {
		t.Fatal(err)
	}
	if err := vip.SetEar(ctx, client.Right, client.Ear{Text: "vip"}); err != nil {
		t.Fatal(err)
	}
	if e := next(t, low); e.Kind != client.Evicted || e.Side != client.Right {
		t.Fatalf("%+v", e)
	}
	_, rr, _ := r.d.snapshot()
	if rr.Text != "vip" {
		t.Fatal(rr)
	}
}

// A client that dies without saying goodbye: its connection closes, and the
// session, with everything it showed, must go.
func TestCrashedClientVanishes(t *testing.T) {
	r := newRig(t, core.Config{})
	ctx := context.Background()
	var mu sync.Mutex
	var conns []net.Conn
	rpc := notchdv1connect.NewNotchdClient(&http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			c, err := d.DialContext(ctx, "unix", r.path)
			mu.Lock()
			conns = append(conns, c)
			mu.Unlock()
			return c, err
		},
	}}, "http://notchd")
	reg, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: "doomed"}))
	if err != nil {
		t.Fatal(err)
	}
	id := reg.Msg.SessionId
	st, err := rpc.Events(ctx, connect.NewRequest(&notchdv1.EventsRequest{SessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	eventually(t, "stream attached", func() bool { return r.a.Sessions() == 1 })
	if _, err := rpc.SetEar(ctx, connect.NewRequest(&notchdv1.SetEarRequest{SessionId: id, Side: notchdv1.Side_SIDE_LEFT, Text: "x"})); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.ShowMenu(ctx, connect.NewRequest(&notchdv1.ShowMenuRequest{SessionId: id, Items: []*notchdv1.MenuItem{{Id: "a", Label: "A"}}})); err != nil {
		t.Fatal(err)
	}
	if l, _, p := r.d.snapshot(); l == nil || p == nil {
		t.Fatal("setup: nothing shown")
	}
	// Closing the sockets is what the kernel does to a killed process.
	mu.Lock()
	for _, c := range conns {
		c.Close()
	}
	mu.Unlock()
	eventually(t, "session gone", func() bool { return r.a.Sessions() == 0 })
	l, _, p := r.d.snapshot()
	if l != nil || p != nil {
		t.Fatal("a crashed client left its ear or menu behind")
	}
}

func TestErrorCodes(t *testing.T) {
	r := newRig(t, core.Config{RateBurst: 2, RatePerSecond: 1, MaxSessions: 2})
	ctx := context.Background()
	rpc := notchdv1connect.NewNotchdClient(httpClient(r.path), "http://notchd")
	code := func(err error) connect.Code { return connect.CodeOf(err) }

	if _, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{})); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("empty app: %v", err)
	}
	if _, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: "a", TtlSeconds: 1 << 31})); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("huge ttl: %v", err)
	}
	if _, err := rpc.ShowMenu(ctx, connect.NewRequest(&notchdv1.ShowMenuRequest{SessionId: "nope", TimeoutSeconds: 1 << 31})); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("huge menu timeout: %v", err)
	}
	if _, err := rpc.Notify(ctx, connect.NewRequest(&notchdv1.NotifyRequest{SessionId: "nope", Text: "x"})); code(err) != connect.CodeNotFound {
		t.Fatalf("unknown session: %v", err)
	}
	if _, err := rpc.Unregister(ctx, connect.NewRequest(&notchdv1.UnregisterRequest{SessionId: "nope"})); code(err) != connect.CodeNotFound {
		t.Fatalf("unregister: %v", err)
	}
	if _, err := rpc.SetEar(ctx, connect.NewRequest(&notchdv1.SetEarRequest{SessionId: "nope", Side: notchdv1.Side_SIDE_LEFT, Text: "x"})); code(err) != connect.CodeNotFound {
		t.Fatalf("setear: %v", err)
	}
	if _, err := rpc.ShowMenu(ctx, connect.NewRequest(&notchdv1.ShowMenuRequest{SessionId: "nope", Items: []*notchdv1.MenuItem{{Id: "a", Label: "A"}}})); code(err) != connect.CodeNotFound {
		t.Fatalf("showmenu: %v", err)
	}
	// Bounded: an Events call for an unknown session that is accepted would
	// block forever, which must show up as a failure and not as a hang.
	unknown, cancelU := context.WithTimeout(ctx, 3*time.Second)
	defer cancelU()
	st, err := rpc.Events(unknown, connect.NewRequest(&notchdv1.EventsRequest{SessionId: "nope"}))
	if err == nil {
		n := 0
		for st.Receive() {
			n++
		}
		err = st.Err()
		if n != 0 {
			t.Fatalf("%d events for an unknown session", n)
		}
	}
	if code(err) != connect.CodeNotFound {
		t.Fatalf("events: %v", err)
	}
	// The limits are inclusive: the cap itself is accepted, one more is not.
	if r, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: "edge", TtlSeconds: core.MaxTTLSec})); err != nil {
		t.Fatalf("ttl at the cap: %v", err)
	} else if _, err := rpc.Unregister(ctx, connect.NewRequest(&notchdv1.UnregisterRequest{SessionId: r.Msg.SessionId})); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: "edge", TtlSeconds: core.MaxTTLSec + 1})); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("ttl over the cap: %v", err)
	}

	reg, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: "a"}))
	if err != nil {
		t.Fatal(err)
	}
	id := reg.Msg.SessionId
	first, err := rpc.Events(ctx, connect.NewRequest(&notchdv1.EventsRequest{SessionId: id}))
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// A second stream for the same session is refused. A bound on the wait
	// turns "accepted" into a failure instead of a hang.
	second, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if st, err := rpc.Events(second, connect.NewRequest(&notchdv1.EventsRequest{SessionId: id})); err == nil {
		for st.Receive() {
		}
		err = st.Err()
		st.Close()
		if code(err) != connect.CodeAlreadyExists {
			t.Fatalf("second stream: %v", err)
		}
	} else if code(err) != connect.CodeAlreadyExists {
		t.Fatalf("second stream: %v", err)
	}
	if _, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: "b"})); err != nil {
		t.Fatal(err)
	}
	if _, err := rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: "c"})); code(err) != connect.CodeResourceExhausted {
		t.Fatalf("session cap: %v", err)
	}
	for i := 0; i < 2; i++ {
		_, _ = rpc.Notify(ctx, connect.NewRequest(&notchdv1.NotifyRequest{SessionId: id, Text: "x"}))
	}
	if _, err := rpc.Notify(ctx, connect.NewRequest(&notchdv1.NotifyRequest{SessionId: id, Text: "x"})); code(err) != connect.CodeResourceExhausted {
		t.Fatalf("rate: %v", err)
	}
}

func TestMenuTimeoutBoundary(t *testing.T) {
	r := newRig(t, core.Config{})
	ctx := context.Background()
	rpc := notchdv1connect.NewNotchdClient(httpClient(r.path), "http://notchd")
	s, err := r.c.Register(ctx, "m", client.Icon{})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	items := []*notchdv1.MenuItem{{Id: "a", Label: "A"}}
	id := s.ID()
	if _, err := rpc.ShowMenu(ctx, connect.NewRequest(&notchdv1.ShowMenuRequest{SessionId: id, Items: items, TimeoutSeconds: core.MaxMenuTimeoutSec})); err != nil {
		t.Fatalf("timeout at the cap: %v", err)
	}
	if _, err := rpc.ShowMenu(ctx, connect.NewRequest(&notchdv1.ShowMenuRequest{SessionId: id, Items: items, TimeoutSeconds: core.MaxMenuTimeoutSec + 1})); connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("timeout over the cap: %v", err)
	}
}

func httpClient(path string) *http.Client {
	return &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
	}}
}

// The README's curl example, spelled in Go: plain HTTP/1.1, JSON, no client
// library.
func TestCurlStyleJSON(t *testing.T) {
	r := newRig(t, core.Config{})
	hc := httpClient(r.path)
	post := func(method, body string) (int, string) {
		req, _ := http.NewRequest("POST", "http://localhost/notchd.v1.Notchd/"+method, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Connect-Protocol-Version", "1")
		resp, err := hc.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	code, body := post("Register", `{"app":"curl"}`)
	if code != 200 || !strings.Contains(body, `"sessionId"`) {
		t.Fatalf("%d %s", code, body)
	}
	id := body[strings.Index(body, `"sessionId":"`)+len(`"sessionId":"`):]
	id = id[:strings.IndexByte(id, '"')]
	if code, body = post("SetEar", `{"sessionId":"`+id+`","side":"SIDE_LEFT","text":"hi"}`); code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if l, _, _ := r.d.snapshot(); l == nil || l.Text != "hi" {
		t.Fatalf("%+v", l)
	}
	if code, body = post("SetEar", `{"sessionId":"`+id+`","side":"SIDE_LEFT","text":"`+strings.Repeat("x", 300)+`"}`); code != 400 || !strings.Contains(body, "invalid_argument") {
		t.Fatalf("%d %s", code, body)
	}
}

func TestOversizedRequestIsRefusedBeforeParsing(t *testing.T) {
	r := newRig(t, core.Config{})
	hc := httpClient(r.path)
	body := `{"app":"` + strings.Repeat("a", server.MaxRequestBytes+10) + `"}`
	req, _ := http.NewRequest("POST", "http://localhost/notchd.v1.Notchd/Register", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.StatusCode == 200 || r.a.Sessions() != 0 {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
}

// The largest legal menu, sent as JSON, must not trip the size cap: its icons
// grow by 4/3 as base64, and 32 KiB is left for the text.
func TestLargestLegalMenuFitsTheJSONCap(t *testing.T) {
	icons := base64.StdEncoding.EncodedLen(core.MaxRequestIcons)
	if icons+32<<10 > server.MaxRequestBytes {
		t.Fatalf("%d bytes of base64 icons plus 32 KiB exceed the cap %d", icons, server.MaxRequestBytes)
	}
	r := newRig(t, core.Config{})
	hc := httpClient(r.path)
	body := `{"sessionId":"` + strings.Repeat("a", icons) + `"}`
	req, _ := http.NewRequest("POST", "http://localhost/notchd.v1.Notchd/ShowMenu", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := hc.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if strings.Contains(string(b), "resource_exhausted") {
		t.Fatalf("a body of %d bytes was refused for its size: %s", len(body), b)
	}
}

// One handler, three protocols (connect-go README): the same service answers
// gRPC and gRPC-Web clients.
func TestGRPCAndGRPCWeb(t *testing.T) {
	r := newRig(t, core.Config{})
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", r.path)
	}}
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetUnencryptedHTTP2(true)
	grpc := notchdv1connect.NewNotchdClient(&http.Client{Transport: tr}, "http://notchd", connect.WithGRPC())
	if _, err := grpc.Register(context.Background(), connect.NewRequest(&notchdv1.RegisterRequest{App: "grpc"})); err != nil {
		t.Fatalf("grpc: %v", err)
	}
	web := notchdv1connect.NewNotchdClient(httpClient(r.path), "http://notchd", connect.WithGRPCWeb())
	if _, err := web.Register(context.Background(), connect.NewRequest(&notchdv1.RegisterRequest{App: "web"})); err != nil {
		t.Fatalf("grpc-web: %v", err)
	}
	if r.a.Sessions() != 2 {
		t.Fatal(r.a.Sessions())
	}
}

func TestListenPermissionsStaleAndRunning(t *testing.T) {
	dir := shortDir(t)
	path := filepath.Join(dir, "d", "n.sock")
	l, err := server.Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	for p, want := range map[string]os.FileMode{path: 0o600, filepath.Dir(path): 0o700} {
		fi, err := os.Stat(p)
		if err != nil || fi.Mode().Perm() != want {
			t.Fatalf("%s: %v %v", p, fi, err)
		}
	}
	if _, err := server.Listen(path); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("a live socket must be refused: %v", err)
	}
	// Close without unlinking, like a killed daemon: the next start replaces it.
	l.(interface{ Close() error }).Close()
	os.Remove(path) // net's Close unlinks already; recreate a stale one below
	stale, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	stale.(*net.UnixListener).SetUnlinkOnClose(false)
	stale.Close()
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("setup: no stale socket")
	}
	l2, err := server.Listen(path)
	if err != nil {
		t.Fatalf("stale socket: %v", err)
	}
	l2.Close()
	// A file that is not a socket is never deleted.
	os.Remove(path)
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := server.Listen(path); err == nil || !strings.Contains(err.Error(), "not a socket") {
		t.Fatalf("%v", err)
	}
	if b, _ := os.ReadFile(path); !bytes.Equal(b, []byte("keep")) {
		t.Fatal("the file was touched")
	}
	// The directory cannot be created under a file.
	if _, err := server.Listen(filepath.Join(path, "x", "n.sock")); err == nil {
		t.Fatal("expected an error")
	}
}

func TestConnectionCap(t *testing.T) {
	r := newRig(t, core.Config{})
	var held []net.Conn
	defer func() {
		for _, c := range held {
			c.Close()
		}
	}()
	for i := 0; i < server.MaxConns; i++ {
		c, err := net.Dial("unix", r.path)
		if err != nil {
			t.Fatal(err)
		}
		held = append(held, c)
	}
	// Let the accept loop take all of them, then one more: it must be closed.
	extra, err := net.Dial("unix", r.path)
	if err != nil {
		t.Fatal(err)
	}
	defer extra.Close()
	extra.SetReadDeadline(time.Now().Add(5 * time.Second))
	eventually(t, "extra connection closed", func() bool {
		extra.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
		_, err := extra.Read(make([]byte, 1))
		ne, timeout := err.(net.Error)
		return err != nil && !(timeout && ne.Timeout())
	})
	// Freeing one makes room again.
	held[0].Close()
	eventually(t, "room again", func() bool {
		_, err := r.c.Register(context.Background(), "again", client.Icon{})
		return err == nil
	})
}

func TestSocketPathUnderTheConfigDir(t *testing.T) {
	home := shortDir(t)
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
	cfg, err := os.UserConfigDir()
	if err != nil {
		t.Fatal(err)
	}
	got, err := server.SocketPath()
	if err != nil || got != filepath.Join(cfg, "notchd", "notchd.sock") {
		t.Fatalf("%q %v", got, err)
	}
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if _, err := server.SocketPath(); err == nil {
		t.Fatal("expected an error without a home")
	}
}
