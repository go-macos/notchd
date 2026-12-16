package server

import (
	"context"
	"net"
	"net/http"
	"os"

	"github.com/go-macos/notchd/internal/core"
)

type peerKey struct{}

// PeerFrom returns the credentials of the process on the other end of the
// connection that carries ctx.
func PeerFrom(ctx context.Context) (core.Peer, bool) {
	p, ok := ctx.Value(peerKey{}).(core.Peer)
	return p, ok
}

// connContext reads the peer credentials once per connection. A failure leaves
// the context without a peer, which sameUser then refuses.
func connContext(ctx context.Context, c net.Conn) context.Context {
	if lc, ok := c.(*limitedConn); ok {
		c = lc.Conn
	}
	p, err := peerOf(c)
	if err != nil {
		return ctx
	}
	return context.WithValue(ctx, peerKey{}, p)
}

// sameUser admits only a process of the user running the daemon. The socket's
// 0600 mode already keeps other users out; this checks it again from the
// kernel's own record of who connected, so a socket someone loosened is still
// closed to other users.
func sameUser(next http.Handler) http.Handler {
	uid := os.Getuid()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := PeerFrom(r.Context())
		if !ok || p.UID != uid {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
