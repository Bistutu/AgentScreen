//go:build linux

package displaycore

import (
	"net"
	"os"
	"syscall"
)

const maxUnixSunPath = 108

// isLocalAccountConn verifies the peer on a Unix domain socket runs under the same EUID
// using Linux SO_PEERCRED (Ucred).
func isLocalAccountConn(conn net.Conn) bool {
	uc, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return false
	}
	var allowed bool
	_ = raw.Control(func(fd uintptr) {
		cred, cerr := syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
		if cerr == nil && cred != nil && int(cred.Uid) == os.Geteuid() {
			allowed = true
		}
	})
	return allowed
}
