// Package server exposes the arbiter as the notchd.v1.Notchd service over a
// Unix socket. connect-go serves the one handler as Connect, gRPC and gRPC-Web
// (connect-go README: "Handlers ... support the Connect, gRPC, and gRPC-Web
// protocols"), so curl, grpcurl and a browser client reach the same code.
package server

import (
	"context"
	"errors"
	"fmt"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/go-macos/notchd/gen/notchd/v1"
	"github.com/go-macos/notchd/gen/notchd/v1/notchdv1connect"
	"github.com/go-macos/notchd/internal/core"
)

// MaxRequestBytes bounds one request message before it is parsed. The largest
// legal menu carries core.MaxRequestIcons of PNG, which the JSON encoding
// (curl) inflates by 4/3 as base64 (349,528 bytes); the rest is text.
const MaxRequestBytes = 384 << 10

// Service implements notchdv1connect.NotchdHandler on top of an Arbiter.
type Service struct {
	A *core.Arbiter
	// Shortcut is what the ears' hot key was granted, for Ears to report. It
	// is set before the service starts and not changed after. Nil: none.
	Shortcut *Shortcut
}

// Shortcut says what the ears' hot key was GRANTED, which is not always what
// was asked for: the fallback ladder moves a combination another application
// holds. Both are written as the glyphs on the keys.
type Shortcut struct {
	// Granted is the combination held; empty when none is (off, or refused).
	Granted string
	// Wanted is the combination asked for, set only when it is not Granted.
	Wanted string
}

var _ notchdv1connect.NotchdHandler = (*Service)(nil)

func toIcon(i *notchdv1.Icon) core.Icon {
	// The generated getters are nil-safe: no icon is the empty icon.
	return core.Icon{PNG: i.GetPng(), Symbol: i.GetSymbol()}
}

func seconds(n uint32) time.Duration { return time.Duration(n) * time.Second }

// fail maps a core error to the Connect code a client can act on.
func fail(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, core.ErrInvalid):
		return connect.NewError(connect.CodeInvalidArgument, err)
	case errors.Is(err, core.ErrNotFound):
		return connect.NewError(connect.CodeNotFound, err)
	case errors.Is(err, core.ErrExhausted), errors.Is(err, core.ErrRate):
		return connect.NewError(connect.CodeResourceExhausted, err)
	case errors.Is(err, core.ErrExists):
		return connect.NewError(connect.CodeAlreadyExists, err)
	}
	return connect.NewError(connect.CodeInternal, err)
}

// Register opens a session for the calling process.
func (s *Service) Register(ctx context.Context, r *connect.Request[notchdv1.RegisterRequest]) (*connect.Response[notchdv1.RegisterResponse], error) {
	peer, _ := PeerFrom(ctx)
	// A uint32 of seconds fits a Duration (4.3e18 ns < 9.2e18), and core
	// refuses anything above MaxTTLSec.
	id, err := s.A.Register(r.Msg.GetApp(), toIcon(r.Msg.GetIcon()), seconds(r.Msg.GetTtlSeconds()), peer)
	if err != nil {
		return nil, fail(err)
	}
	return connect.NewResponse(&notchdv1.RegisterResponse{SessionId: id}), nil
}

// Unregister ends a session and everything it showed.
func (s *Service) Unregister(_ context.Context, r *connect.Request[notchdv1.UnregisterRequest]) (*connect.Response[notchdv1.Empty], error) {
	return connect.NewResponse(&notchdv1.Empty{}), fail(s.A.Unregister(r.Msg.GetSessionId()))
}

// SetEar sets or clears one ear.
func (s *Service) SetEar(_ context.Context, r *connect.Request[notchdv1.SetEarRequest]) (*connect.Response[notchdv1.Empty], error) {
	m := r.Msg
	err := s.A.SetEar(m.GetSessionId(), core.Side(m.GetSide()), core.EarSpec{Icon: toIcon(m.GetIcon()), Text: m.GetText(), Badge: m.GetBadge()})
	return connect.NewResponse(&notchdv1.Empty{}), fail(err)
}

func toItems(in []*notchdv1.MenuItem) []core.MenuItem {
	out := make([]core.MenuItem, 0, len(in))
	for _, it := range in {
		out = append(out, core.MenuItem{
			ID: it.GetId(), Label: it.GetLabel(), Icon: toIcon(it.GetIcon()),
			Submenu: toItems(it.GetSubmenu()), Disabled: it.GetDisabled(),
		})
	}
	return out
}

// ShowMenu queues a menu.
func (s *Service) ShowMenu(_ context.Context, r *connect.Request[notchdv1.ShowMenuRequest]) (*connect.Response[notchdv1.ShowMenuResponse], error) {
	m := r.Msg
	// As for the ttl: core refuses a timeout above MaxMenuTimeoutSec.
	pos, err := s.A.ShowMenu(m.GetSessionId(), toItems(m.GetItems()), seconds(m.GetTimeoutSeconds()))
	if err != nil {
		return nil, fail(err)
	}
	return connect.NewResponse(&notchdv1.ShowMenuResponse{Position: uint32(pos)}), nil
}

// Notify queues a notification.
func (s *Service) Notify(_ context.Context, r *connect.Request[notchdv1.NotifyRequest]) (*connect.Response[notchdv1.NotifyResponse], error) {
	m := r.Msg
	var frac *float64
	if m.GetProgress() != nil {
		f := m.GetProgress().GetFraction()
		frac = &f
	}
	pos, err := s.A.Notify(m.GetSessionId(), m.GetText(), m.GetSubtitle(), m.GetDurationMs(), frac)
	if err != nil {
		return nil, fail(err)
	}
	return connect.NewResponse(&notchdv1.NotifyResponse{Position: uint32(pos)}), nil
}

// Ears folds, unfolds or toggles the ears, or just reports their state.
func (s *Service) Ears(_ context.Context, r *connect.Request[notchdv1.EarsRequest]) (*connect.Response[notchdv1.EarsResponse], error) {
	var folded bool
	var err error
	switch a := r.Msg.GetAction(); a {
	case notchdv1.EarsAction_EARS_ACTION_UNSPECIFIED:
		folded = s.A.EarsFolded()
	case notchdv1.EarsAction_EARS_ACTION_FOLD:
		folded, err = s.A.SetEarsFolded(true)
	case notchdv1.EarsAction_EARS_ACTION_UNFOLD:
		folded, err = s.A.SetEarsFolded(false)
	case notchdv1.EarsAction_EARS_ACTION_TOGGLE:
		folded, err = s.A.ToggleEars()
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, fmt.Errorf("unknown ears action %d", a))
	}
	if err != nil {
		return nil, fail(err)
	}
	resp := &notchdv1.EarsResponse{Folded: folded}
	if s.Shortcut != nil {
		resp.Shortcut, resp.Wanted = s.Shortcut.Granted, s.Shortcut.Wanted
	}
	return connect.NewResponse(resp), nil
}

func toEvent(e core.Event) *notchdv1.Event {
	switch e.Kind {
	case core.EvMenuSelected:
		return &notchdv1.Event{Event: &notchdv1.Event_MenuSelected{MenuSelected: &notchdv1.MenuSelected{Path: e.Path}}}
	case core.EvEvicted:
		return &notchdv1.Event{Event: &notchdv1.Event_Evicted{Evicted: &notchdv1.Evicted{Side: notchdv1.Side(e.Side)}}}
	}
	return &notchdv1.Event{Event: &notchdv1.Event_Dismissed{Dismissed: &notchdv1.Dismissed{Reason: notchdv1.Dismissed_Reason(e.Reason)}}}
}

// Events streams what happens to a session. Holding the stream open is what
// keeps the session alive: when it ends, for whatever reason (the client
// returned, crashed, or lost its connection), the session ends with it.
func (s *Service) Events(ctx context.Context, r *connect.Request[notchdv1.EventsRequest], st *connect.ServerStream[notchdv1.Event]) error {
	id := r.Msg.GetSessionId()
	ch, err := s.A.Attach(id)
	if err != nil {
		return fail(err)
	}
	defer s.A.Detach(id)
	return pump(ctx, ch, st.Send)
}

// pump sends the Attached event, then each core event, until the context ends,
// the session closes (Unregister or expiry) or send fails.
func pump(ctx context.Context, ch <-chan core.Event, send func(*notchdv1.Event) error) error {
	if err := send(&notchdv1.Event{Event: &notchdv1.Event_Attached{Attached: &notchdv1.Attached{}}}); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e, ok := <-ch:
			if !ok {
				return nil
			}
			if err := send(toEvent(e)); err != nil {
				return err
			}
		}
	}
}
