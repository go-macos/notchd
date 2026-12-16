//go:build !darwin && !linux

package server

import (
	"errors"
	"net"

	"github.com/go-macos/notchd/internal/core"
)

// peerOf refuses: with no kernel record of the caller, no connection is
// trusted.
func peerOf(net.Conn) (core.Peer, error) {
	return core.Peer{}, errors.New("peer credentials are not available on this platform")
}
