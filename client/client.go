// Package client is the Go client of the notchd daemon: it speaks the
// notchd.v1.Notchd service (Connect over HTTP/2) on the daemon's Unix socket.
//
//	c, err := client.Dial("")           // "" = the default socket
//	s, err := c.Register(ctx, "builder", client.Symbol("hammer.fill"))
//	defer s.Close()
//	s.SetEar(ctx, client.Left, client.Ear{Icon: client.Symbol("bolt.fill"), Text: "82%"})
//	for ev := range s.Events() { ... }
//
// Everything a session shows disappears when it is closed, or when the
// process dies: the daemon notices the connection closing.
package client

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/go-macos/notchd/gen/notchd/v1"
	"github.com/go-macos/notchd/gen/notchd/v1/notchdv1connect"
	"github.com/go-macos/notchd/internal/server"
)

// Icon is PNG bytes or an SF Symbol name. The daemon caps PNG size and pixel
// dimensions; see the README for the limits.
type Icon struct {
	PNG    []byte
	Symbol string
}

// Symbol returns an SF Symbol icon.
func Symbol(name string) Icon { return Icon{Symbol: name} }

// Side is an ear of the notch.
type Side int32

// The two ears.
const (
	Left  Side = Side(notchdv1.Side_SIDE_LEFT)
	Right Side = Side(notchdv1.Side_SIDE_RIGHT)
)

// Ear is what one ear shows. The zero Ear clears it.
type Ear struct {
	Icon  Icon
	Text  string
	Badge string
}

// MenuItem is a row of a menu; Submenu makes it open a second level.
type MenuItem struct {
	ID       string
	Label    string
	Icon     Icon
	Submenu  []MenuItem
	Disabled bool
}

// EventKind says which fields of an Event are meaningful.
type EventKind int

// The kinds of event.
const (
	// MenuSelected: Path holds the ids of the chosen row.
	MenuSelected EventKind = iota + 1
	// Dismissed: a panel of the session left without a selection.
	Dismissed
	// Evicted: the ear on Side lost its slot to a higher priority app.
	Evicted
)

// Event is something that happened to the session.
type Event struct {
	Kind EventKind
	Path []string
	Side Side
}

// Client is a connection to the daemon.
type Client struct {
	rpc  notchdv1connect.NotchdClient
	http *http.Client
}

// Dial prepares a client for the socket at path ("" = the default). It does
// not connect until the first call.
func Dial(path string) (*Client, error) {
	if path == "" {
		p, err := server.SocketPath()
		if err != nil {
			return nil, err
		}
		path = p
	}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", path)
		},
		MaxIdleConns:    4,
		IdleConnTimeout: time.Minute,
	}
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetUnencryptedHTTP2(true)
	hc := &http.Client{Transport: tr}
	return &Client{rpc: notchdv1connect.NewNotchdClient(hc, "http://notchd"), http: hc}, nil
}

// Close drops the idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// EarsAction says what to do with the ears of the notch.
type EarsAction int32

// The actions of Client.Ears.
const (
	// EarsState changes nothing and reports the state.
	EarsState  = EarsAction(notchdv1.EarsAction_EARS_ACTION_UNSPECIFIED)
	EarsFold   = EarsAction(notchdv1.EarsAction_EARS_ACTION_FOLD)
	EarsUnfold = EarsAction(notchdv1.EarsAction_EARS_ACTION_UNFOLD)
	EarsToggle = EarsAction(notchdv1.EarsAction_EARS_ACTION_TOGGLE)
)

// Ears folds, unfolds or toggles the ears of the notch, and reports whether
// they are folded afterwards. Folded, the collapsed panel is exactly the notch,
// which shows what is under the ears. It needs no session.
func (c *Client) Ears(ctx context.Context, a EarsAction) (folded bool, err error) {
	info, err := c.EarsInfo(ctx, a)
	return info.Folded, err
}

// EarsInfo is the state of the ears and of the hot key that folds them.
type EarsInfo struct {
	// Folded is the state after the request.
	Folded bool
	// Shortcut is the combination the daemon was granted, as the glyphs on the
	// keys ("⌃⌥⌘F8"); empty when it holds none.
	Shortcut string
	// Wanted is the combination asked for, set only when it is not Shortcut:
	// the fallback ladder moved it, or nothing could be claimed.
	Wanted string
}

// EarsInfo is Ears, and also reports the hot key as GRANTED, which the
// fallback ladder may have moved from the one asked for.
func (c *Client) EarsInfo(ctx context.Context, a EarsAction) (EarsInfo, error) {
	resp, err := c.rpc.Ears(ctx, connect.NewRequest(&notchdv1.EarsRequest{Action: notchdv1.EarsAction(a)}))
	if err != nil {
		return EarsInfo{}, err
	}
	m := resp.Msg
	return EarsInfo{Folded: m.GetFolded(), Shortcut: m.GetShortcut(), Wanted: m.GetWanted()}, nil
}

func icon(i Icon) *notchdv1.Icon {
	if i.PNG == nil && i.Symbol == "" {
		return nil
	}
	return &notchdv1.Icon{Png: i.PNG, Symbol: i.Symbol}
}

// Session is one registered app. Its Events stream is held open for as long
// as the session lives: that is what ties the session to this process.
type Session struct {
	c      *Client
	id     string
	events chan Event
	cancel context.CancelFunc
}

// Register opens a session and starts its event stream.
func (c *Client) Register(ctx context.Context, app string, ic Icon) (*Session, error) {
	resp, err := c.rpc.Register(ctx, connect.NewRequest(&notchdv1.RegisterRequest{App: app, Icon: icon(ic)}))
	if err != nil {
		return nil, err
	}
	sctx, cancel := context.WithCancel(context.Background())
	st, err := c.rpc.Events(sctx, connect.NewRequest(&notchdv1.EventsRequest{SessionId: resp.Msg.SessionId}))
	s := &Session{c: c, id: resp.Msg.SessionId, events: make(chan Event, 16), cancel: cancel}
	// The first event says the stream is attached; wait for it so that a
	// returned session is already held alive by its stream. connect-go reports
	// a transport failure here, on the first Receive, not from the call above.
	if err == nil && st.Receive() {
		go s.pump(st)
		return s, nil
	}
	if err == nil {
		err = st.Err()
		_ = st.Close()
	}
	cancel()
	if err == nil {
		err = errors.New("notchd: event stream ended before it attached")
	}
	return nil, err
}

func (s *Session) pump(st *connect.ServerStreamForClient[notchdv1.Event]) {
	defer close(s.events)
	defer st.Close()
	for st.Receive() {
		e := st.Msg()
		var ev Event
		switch x := e.GetEvent().(type) {
		case *notchdv1.Event_MenuSelected:
			ev = Event{Kind: MenuSelected, Path: x.MenuSelected.GetPath()}
		case *notchdv1.Event_Evicted:
			ev = Event{Kind: Evicted, Side: Side(x.Evicted.GetSide())}
		default:
			ev = Event{Kind: Dismissed}
		}
		select {
		case s.events <- ev:
		default: // a reader that never reads loses events, not the daemon's memory
		}
	}
}

// Events delivers what happens to the session; it is closed when the stream
// ends (Close, or the daemon going away).
func (s *Session) Events() <-chan Event { return s.events }

// ID is the session token. Treat it as a secret: whoever holds it can act as
// the session.
func (s *Session) ID() string { return s.id }

// SetEar sets one ear; the zero Ear clears it.
func (s *Session) SetEar(ctx context.Context, side Side, e Ear) error {
	_, err := s.c.rpc.SetEar(ctx, connect.NewRequest(&notchdv1.SetEarRequest{
		SessionId: s.id, Side: notchdv1.Side(side), Icon: icon(e.Icon), Text: e.Text, Badge: e.Badge,
	}))
	return err
}

func items(in []MenuItem) []*notchdv1.MenuItem {
	out := make([]*notchdv1.MenuItem, 0, len(in))
	for _, it := range in {
		out = append(out, &notchdv1.MenuItem{Id: it.ID, Label: it.Label, Icon: icon(it.Icon), Submenu: items(it.Submenu), Disabled: it.Disabled})
	}
	return out
}

// ShowMenu queues a menu and returns its place in the queue (0 = on screen).
// timeout 0 means the daemon's default.
func (s *Session) ShowMenu(ctx context.Context, menu []MenuItem, timeout time.Duration) (int, error) {
	r, err := s.c.rpc.ShowMenu(ctx, connect.NewRequest(&notchdv1.ShowMenuRequest{
		SessionId: s.id, Items: items(menu), TimeoutSeconds: uint32(timeout / time.Second),
	}))
	if err != nil {
		return 0, err
	}
	return int(r.Msg.Position), nil
}

// Notification is a queued notice; Progress, when not nil, adds a bar (0..1).
type Notification struct {
	Text     string
	Subtitle string
	Duration time.Duration
	Progress *float64
}

// Notify queues a notification and returns its place in the queue.
func (s *Session) Notify(ctx context.Context, n Notification) (int, error) {
	req := &notchdv1.NotifyRequest{SessionId: s.id, Text: n.Text, Subtitle: n.Subtitle, DurationMs: uint32(n.Duration / time.Millisecond)}
	if n.Progress != nil {
		req.Progress = &notchdv1.Progress{Fraction: *n.Progress}
	}
	r, err := s.c.rpc.Notify(ctx, connect.NewRequest(req))
	if err != nil {
		return 0, err
	}
	return int(r.Msg.Position), nil
}

// Close unregisters the session and everything it showed. Safe to call twice.
func (s *Session) Close() error {
	_, err := s.c.rpc.Unregister(context.Background(), connect.NewRequest(&notchdv1.UnregisterRequest{SessionId: s.id}))
	s.cancel()
	if connect.CodeOf(err) == connect.CodeNotFound {
		return nil
	}
	return err
}
