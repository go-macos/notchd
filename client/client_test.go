package client

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/go-macos/notchd/gen/notchd/v1"
	"github.com/go-macos/notchd/gen/notchd/v1/notchdv1connect"
)

func TestIcon(t *testing.T) {
	if icon(Icon{}) != nil {
		t.Fatal("the zero icon must not be sent")
	}
	if g := icon(Icon{Symbol: "bell"}); g == nil || g.GetSymbol() != "bell" {
		t.Fatalf("symbol: %v", g)
	}
	if g := icon(Icon{PNG: []byte{1}}); g == nil || len(g.GetPng()) != 1 {
		t.Fatalf("png: %v", g)
	}
}

func TestDialWithoutAHomeFails(t *testing.T) {
	t.Setenv("HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "")
	if _, err := os.UserConfigDir(); err == nil {
		t.Skip("this platform finds a config dir without HOME")
	}
	if _, err := Dial(""); err == nil {
		t.Fatal("the default socket path was derived from nothing")
	}
}

// rt answers by path: Register succeeds, everything else fails at the
// transport, as a daemon that died right after the registration would.
type rt struct{ boom error }

func (r rt) RoundTrip(req *http.Request) (*http.Response, error) {
	if !strings.HasSuffix(req.URL.Path, "/Register") {
		return nil, r.boom
	}
	b, _ := proto.Marshal(&notchdv1.RegisterResponse{SessionId: "s1"})
	return &http.Response{
		StatusCode: 200, Proto: "HTTP/1.1", ProtoMajor: 1, ProtoMinor: 1,
		Header: http.Header{"Content-Type": {"application/proto"}},
		Body:   io.NopCloser(bytes.NewReader(b)), Request: req,
	}, nil
}

func TestRegisterFailsWhenTheStreamCannotOpen(t *testing.T) {
	boom := errors.New("boom")
	hc := &http.Client{Transport: rt{boom}}
	c := &Client{rpc: notchdv1connect.NewNotchdClient(hc, "http://notchd"), http: hc}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := c.Register(ctx, "x", Icon{})
	if err == nil || s != nil || !strings.Contains(err.Error(), "boom") {
		t.Fatalf("%v %v", s, err)
	}
}

func TestRegisterFailsWhenTheDaemonIsAbsent(t *testing.T) {
	boom := errors.New("down")
	hc := &http.Client{Transport: rt{boom}}
	c := &Client{rpc: notchdv1connect.NewNotchdClient(hc, "http://notchd"), http: hc}
	// Register itself fails at the transport: nothing is returned.
	failing := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, boom })}
	c.rpc = notchdv1connect.NewNotchdClient(failing, "http://notchd")
	if s, err := c.Register(context.Background(), "x", Icon{}); err == nil || s != nil || connect.CodeOf(err) != connect.CodeUnavailable {
		t.Fatalf("%v %v", s, err)
	}
}

func TestCallsReportTransportFailures(t *testing.T) {
	boom := errors.New("down")
	hc := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) { return nil, boom })}
	s := &Session{c: &Client{rpc: notchdv1connect.NewNotchdClient(hc, "http://notchd"), http: hc}, id: "s", cancel: func() {}}
	ctx := context.Background()
	if _, err := s.ShowMenu(ctx, []MenuItem{{ID: "a", Label: "A"}}, 0); err == nil {
		t.Fatal("ShowMenu hid the failure")
	}
	if _, err := s.Notify(ctx, Notification{Text: "x"}); err == nil {
		t.Fatal("Notify hid the failure")
	}
	if err := s.SetEar(ctx, Left, Ear{Text: "x"}); err == nil {
		t.Fatal("SetEar hid the failure")
	}
	if err := s.Close(); err == nil {
		t.Fatal("Close hid the failure")
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
