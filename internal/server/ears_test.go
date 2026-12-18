package server_test

import (
	"context"
	"errors"
	"testing"

	"connectrpc.com/connect"

	"github.com/go-macos/notchd/client"
	"github.com/go-macos/notchd/gen/notchd/v1"
	"github.com/go-macos/notchd/gen/notchd/v1/notchdv1connect"
	"github.com/go-macos/notchd/internal/core"
)

func (d *disp) isFolded() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.folded
}

func TestEarsOverTheSocket(t *testing.T) {
	r := newRig(t, core.Config{})
	ctx := context.Background()
	for _, s := range []struct {
		action client.EarsAction
		want   bool
	}{
		{client.EarsState, false},
		{client.EarsFold, true},
		{client.EarsState, true},
		{client.EarsFold, true},
		{client.EarsToggle, false},
		{client.EarsToggle, true},
		{client.EarsUnfold, false},
		{client.EarsUnfold, false},
	} {
		got, err := r.c.Ears(ctx, s.action)
		if err != nil || got != s.want {
			t.Fatalf("action %d: %v, %v; want %v", s.action, got, err, s.want)
		}
		if r.d.isFolded() != s.want && s.action != client.EarsState {
			t.Fatalf("action %d: the display is folded=%v, want %v", s.action, r.d.isFolded(), s.want)
		}
	}
}

func TestEarsRefusesAnUnknownAction(t *testing.T) {
	r := newRig(t, core.Config{})
	rpc := notchdv1connect.NewNotchdClient(httpClient(r.path), "http://notchd")
	_, err := rpc.Ears(context.Background(), connect.NewRequest(&notchdv1.EarsRequest{Action: 99}))
	if connect.CodeOf(err) != connect.CodeInvalidArgument {
		t.Fatalf("unknown action: %v", err)
	}
	if _, err := r.c.Ears(context.Background(), client.EarsAction(99)); err == nil {
		t.Fatal("the client sent an unknown action without an error")
	}
	if r.a.EarsFolded() {
		t.Fatal("an unknown action folded the ears")
	}
}

func TestEarsReportsADisplayError(t *testing.T) {
	r := newRig(t, core.Config{})
	r.d.foldErr = errors.New("no screen")
	if _, err := r.c.Ears(context.Background(), client.EarsFold); err == nil {
		t.Fatal("a display error was swallowed")
	}
}
