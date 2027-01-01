//go:build darwin

package displaycore

import (
	"net"
	"os"
	"sync"

	"github.com/ebitengine/purego"
)

const maxUnixSunPath = 104

var (
	peercredOnce sync.Once
	getpeereidFn func(fd int32, euid *uint32, egid *uint32) int32
	peercredErr  error
)

func loadGetpeereid() {
	peercredOnce.Do(func() {
		lib, err := purego.Dlopen("/usr/lib/libSystem.B.dylib", purego.RTLD_LAZY)
		if err != nil {
			peercredErr = err
			return
		}
		purego.RegisterLibFunc(&getpeereidFn, lib, "getpeereid")
	})
}

// isLocalAccountConn verifies the peer on a Unix domain socket runs under the same EUID
// using Darwin's getpeereid(2) (backed by LOCAL_PEERCRED) via purego (zero cgo).
func isLocalAccountConn(conn net.Conn) bool {
	loadGetpeereid()
	if peercredErr != nil || getpeereidFn == nil {
		return false
	}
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
		var uid, gid uint32
		if getpeereidFn(int32(fd), &uid, &gid) == 0 && int(uid) == os.Geteuid() {
			allowed = true
		}
	})
	return allowed
}
