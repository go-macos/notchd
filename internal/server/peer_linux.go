package server

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"

	"github.com/go-macos/notchd/internal/core"
)

// peerOf reads SO_PEERCRED. Only the tests and the CI use this; the daemon
// drives AppKit and is macOS only.
func peerOf(c net.Conn) (core.Peer, error) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return core.Peer{}, errors.New("not a unix connection")
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return core.Peer{}, err
	}
	var p core.Peer
	var serr error
	err = raw.Control(func(fd uintptr) {
		u, e := unix.GetsockoptUcred(int(fd), unix.SOL_SOCKET, unix.SO_PEERCRED)
		if e != nil {
			serr = e
			return
		}
		p = core.Peer{PID: int(u.Pid), UID: int(u.Uid)}
	})
	if err == nil {
		err = serr
	}
	return p, err
}
