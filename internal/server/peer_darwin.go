package server

import (
	"errors"
	"net"

	"golang.org/x/sys/unix"

	"github.com/go-macos/notchd/internal/core"
)

// peerOf asks the kernel who connected: LOCAL_PEERCRED gives the effective uid
// recorded at connect(), LOCAL_PEERPID the pid (SDK sys/un.h: SOL_LOCAL 0,
// LOCAL_PEERCRED 0x001, LOCAL_PEERPID 0x002).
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
		x, e := unix.GetsockoptXucred(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERCRED)
		if e != nil {
			serr = e
			return
		}
		p.UID = int(x.Uid)
		// The pid is informative (logs); failing to read it is not fatal.
		if pid, e := unix.GetsockoptInt(int(fd), unix.SOL_LOCAL, unix.LOCAL_PEERPID); e == nil {
			p.PID = pid
		}
	})
	if err == nil {
		err = serr
	}
	if err != nil {
		return core.Peer{}, &net.OpError{Op: "peercred", Err: err}
	}
	return p, nil
}
