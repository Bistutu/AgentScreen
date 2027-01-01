package x11

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"io"
	"math"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/gen2brain/shm"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/damage"
	mshm "github.com/jezek/xgb/shm"
	"github.com/jezek/xgb/xfixes"
	"github.com/jezek/xgb/xproto"
)

const (
	mfdCloexec      = 0x0001
	mfdAllowSealing = 0x0002

	fAddSeals   = 1033
	fGetSeals   = 1034
	fSealSeal   = 0x0001
	fSealShrink = 0x0002
	fSealGrow   = 0x0004

	requiredMemfdSeals = fSealShrink | fSealGrow | fSealSeal
)

func memfdCreateSyscall() (uintptr, error) {
	switch runtime.GOARCH {
	case "amd64":
		return 319, nil
	case "arm64":
		return 279, nil
	default:
		return 0, fmt.Errorf("memfd_create syscall unsupported on %s", runtime.GOARCH)
	}
}

// createSealedMemfd allocates an anonymous memfd sized byteSize, applies F_SEAL_SHRINK|F_SEAL_GROW|F_SEAL_SEAL,
// verifies the seals via F_GET_SEALS, and returns the fd + mmap slice.
func createSealedMemfd(name string, byteSize int) (int, []byte, error) {
	if byteSize <= 0 || uint64(byteSize) > uint64(math.MaxInt32) {
		return -1, nil, fmt.Errorf("invalid memfd size %d", byteSize)
	}
	sysno, err := memfdCreateSyscall()
	if err != nil {
		return -1, nil, err
	}
	cname, err := syscall.BytePtrFromString(name)
	if err != nil {
		return -1, nil, err
	}
	r1, _, errno := syscall.Syscall(sysno, uintptr(unsafe.Pointer(cname)), uintptr(mfdCloexec|mfdAllowSealing), 0)
	if errno != 0 {
		return -1, nil, fmt.Errorf("memfd_create: %w", errno)
	}
	fd := int(r1)
	ok := false
	defer func() {
		if !ok {
			_ = syscall.Close(fd)
		}
	}()
	if err := syscall.Ftruncate(fd, int64(byteSize)); err != nil {
		return -1, nil, fmt.Errorf("ftruncate memfd: %w", err)
	}
	if _, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), fAddSeals, requiredMemfdSeals); errno != 0 {
		return -1, nil, fmt.Errorf("fcntl F_ADD_SEALS: %w", errno)
	}
	seals, err := getMemfdSeals(fd)
	if err != nil {
		return -1, nil, err
	}
	if seals&requiredMemfdSeals != requiredMemfdSeals {
		return -1, nil, fmt.Errorf("memfd seal verification failed: got %#x, want bits %#x", seals, requiredMemfdSeals)
	}
	data, err := syscall.Mmap(fd, 0, byteSize, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if err != nil {
		return -1, nil, fmt.Errorf("mmap memfd: %w", err)
	}
	ok = true
	return fd, data, nil
}

func getMemfdSeals(fd int) (int, error) {
	r1, _, errno := syscall.Syscall(syscall.SYS_FCNTL, uintptr(fd), fGetSeals, 0)
	if errno != 0 {
		return 0, fmt.Errorf("fcntl F_GET_SEALS: %w", errno)
	}
	return int(r1), nil
}

// memfdSHMClient manages an isolated raw Unix X11 connection for MIT-SHM 1.2 AttachFd (memfd_create + SCM_RIGHTS)
// so jezek/xgb sequence numbers on the primary control connection can never desync.
type memfdSHMClient struct {
	uc        *net.UnixConn
	root      xproto.Window
	ridBase   uint32
	ridMask   uint32
	nextID    uint32
	shmOpcode byte
	seg       uint32
	fd        int
	data      []byte
	byteSize  int
	closed    bool

	reqBuf [32]byte
	repBuf [32]byte
	detBuf [8]byte
}

func openMemfdSHMClient(display, authorityPath string, byteSize int) (*memfdSHMClient, error) {
	dispNum, err := parseLocalDisplay(display)
	if err != nil {
		return nil, err
	}
	cookie, err := readXauthCookie(authorityPath, dispNum)
	if err != nil {
		return nil, err
	}
	sockPath := fmt.Sprintf("/tmp/.X11-unix/X%d", dispNum)
	uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		uc, err = net.DialUnix("unix", nil, &net.UnixAddr{Name: "@" + sockPath, Net: "unix"})
		if err != nil {
			return nil, fmt.Errorf("dial X11 socket %s: %w", sockPath, err)
		}
	}
	mc := &memfdSHMClient{uc: uc, nextID: 1, fd: -1, byteSize: byteSize}
	ok := false
	defer func() {
		if !ok {
			_ = mc.Close()
		}
	}()
	if err := mc.handshake(cookie); err != nil {
		return nil, err
	}
	shmOp, maj, min, err := mc.queryMITSHM()
	if err != nil {
		return nil, err
	}
	if maj < 1 || (maj == 1 && min < 2) {
		return nil, fmt.Errorf("MIT-SHM %d.%d < 1.2 (AttachFd unavailable)", maj, min)
	}
	mc.shmOpcode = shmOp

	fd, data, err := createSealedMemfd("agentscreen-fb", byteSize)
	if err != nil {
		return nil, err
	}
	mc.fd = fd
	mc.data = data

	seg := mc.allocID()
	msg := make([]byte, 12)
	msg[0] = mc.shmOpcode
	msg[1] = 6 // AttachFd
	binary.LittleEndian.PutUint16(msg[2:4], 3)
	binary.LittleEndian.PutUint32(msg[4:8], seg)
	msg[8] = 0 // readOnly=false so X server can write pixels
	oob := syscall.UnixRights(fd)
	if _, _, err := mc.uc.WriteMsgUnix(msg, oob, nil); err != nil {
		return nil, fmt.Errorf("MIT-SHM AttachFd sendmsg: %w", err)
	}
	// Synchronize with GetInputFocus so any AttachFd error packet is surfaced immediately.
	if err := mc.syncRoundTrip(); err != nil {
		return nil, fmt.Errorf("MIT-SHM AttachFd rejected: %w", err)
	}
	mc.seg = seg
	ok = true
	return mc, nil
}

func (m *memfdSHMClient) allocID() uint32 {
	id := m.ridBase | (m.nextID & m.ridMask)
	m.nextID++
	return id
}

func (m *memfdSHMClient) handshake(cookie []byte) error {
	const proto = "MIT-MAGIC-COOKIE-1"
	pad := func(n int) int { return (4 - (n % 4)) % 4 }
	req := make([]byte, 0, 64)
	req = append(req, 'l', 0)
	req = binary.LittleEndian.AppendUint16(req, 11)
	req = binary.LittleEndian.AppendUint16(req, 0)
	if len(cookie) > 0 {
		req = binary.LittleEndian.AppendUint16(req, uint16(len(proto)))
		req = binary.LittleEndian.AppendUint16(req, uint16(len(cookie)))
		req = append(req, 0, 0)
		req = append(req, proto...)
		req = append(req, make([]byte, pad(len(proto)))...)
		req = append(req, cookie...)
		req = append(req, make([]byte, pad(len(cookie)))...)
	} else {
		req = append(req, 0, 0, 0, 0, 0, 0)
	}
	if _, err := m.uc.Write(req); err != nil {
		return err
	}
	hdr := make([]byte, 8)
	if _, err := io.ReadFull(m.uc, hdr); err != nil {
		return err
	}
	addLen := int(binary.LittleEndian.Uint16(hdr[6:8])) * 4
	body := make([]byte, addLen)
	if _, err := io.ReadFull(m.uc, body); err != nil {
		return err
	}
	if hdr[0] != 1 {
		return fmt.Errorf("X11 setup refused (status %d)", hdr[0])
	}
	m.ridBase = binary.LittleEndian.Uint32(body[4:8])
	m.ridMask = binary.LittleEndian.Uint32(body[8:12])
	vendorLen := int(binary.LittleEndian.Uint16(body[16:18]))
	numFormats := int(body[21])
	scrOff := 32 + vendorLen + pad(vendorLen) + numFormats*8
	if scrOff+4 > len(body) {
		return fmt.Errorf("X11 setup body too short")
	}
	m.root = xproto.Window(binary.LittleEndian.Uint32(body[scrOff : scrOff+4]))
	return nil
}

func (m *memfdSHMClient) readReply() ([]byte, error) {
	for {
		pkt := m.repBuf[:]
		if _, err := io.ReadFull(m.uc, pkt); err != nil {
			return nil, err
		}
		switch pkt[0] {
		case 0: // Error
			return nil, fmt.Errorf("X11 error code=%d major=%d minor=%d", pkt[1], pkt[10], binary.LittleEndian.Uint16(pkt[8:10]))
		case 1: // Reply
			extra := int(binary.LittleEndian.Uint32(pkt[4:8])) * 4
			if extra > 0 {
				if _, err := io.CopyN(io.Discard, m.uc, int64(extra)); err != nil {
					return nil, err
				}
			}
			return pkt, nil
		default:
			// Ignore asynchronous events.
		}
	}
}

func (m *memfdSHMClient) queryMITSHM() (byte, uint16, uint16, error) {
	const name = "MIT-SHM"
	pad := (4 - (len(name) % 4)) % 4
	q := make([]byte, 8+len(name)+pad)
	q[0] = 98 // QueryExtension
	binary.LittleEndian.PutUint16(q[2:4], uint16(len(q)/4))
	binary.LittleEndian.PutUint16(q[4:6], uint16(len(name)))
	copy(q[8:], name)
	if _, err := m.uc.Write(q); err != nil {
		return 0, 0, 0, err
	}
	rep, err := m.readReply()
	if err != nil {
		return 0, 0, 0, err
	}
	if rep[8] == 0 {
		return 0, 0, 0, errors.New("MIT-SHM extension not present")
	}
	op := rep[9]
	qv := []byte{op, 0, 1, 0} // QueryVersion, len=1 word
	if _, err := m.uc.Write(qv); err != nil {
		return 0, 0, 0, err
	}
	qvRep, err := m.readReply()
	if err != nil {
		return 0, 0, 0, err
	}
	maj := binary.LittleEndian.Uint16(qvRep[8:10])
	min := binary.LittleEndian.Uint16(qvRep[10:12])
	return op, maj, min, nil
}

func (m *memfdSHMClient) syncRoundTrip() error {
	// GetInputFocus (opcode 43, len=1 word)
	if _, err := m.uc.Write([]byte{43, 0, 1, 0}); err != nil {
		return err
	}
	_, err := m.readReply()
	return err
}

func (m *memfdSHMClient) getImage(drawable xproto.Drawable, rect image.Rectangle) ([]byte, error) {
	need := rect.Dx() * rect.Dy() * 4
	if need <= 0 || need > m.byteSize {
		return nil, fmt.Errorf("rect %v (%d bytes) exceeds memfd buffer %d", rect, need, m.byteSize)
	}
	gi := m.reqBuf[:]
	gi[0] = m.shmOpcode
	gi[1] = 4 // MIT-SHM GetImage
	binary.LittleEndian.PutUint16(gi[2:4], 8)
	binary.LittleEndian.PutUint32(gi[4:8], uint32(drawable))
	binary.LittleEndian.PutUint16(gi[8:10], uint16(int16(rect.Min.X)))
	binary.LittleEndian.PutUint16(gi[10:12], uint16(int16(rect.Min.Y)))
	binary.LittleEndian.PutUint16(gi[12:14], uint16(rect.Dx()))
	binary.LittleEndian.PutUint16(gi[14:16], uint16(rect.Dy()))
	binary.LittleEndian.PutUint32(gi[16:20], 0xffffffff)
	gi[20] = xproto.ImageFormatZPixmap
	gi[21], gi[22], gi[23] = 0, 0, 0
	binary.LittleEndian.PutUint32(gi[24:28], m.seg)
	binary.LittleEndian.PutUint32(gi[28:32], 0)
	if _, err := m.uc.Write(gi); err != nil {
		return nil, err
	}
	if _, err := m.readReply(); err != nil {
		return nil, err
	}
	return m.data[:need], nil
}

func (m *memfdSHMClient) setDeadline(deadline time.Time) {
	if m.uc != nil {
		_ = m.uc.SetDeadline(deadline)
	}
}

func (m *memfdSHMClient) Close() error {
	if m.closed {
		return nil
	}
	m.closed = true
	var firstErr error
	if m.uc != nil {
		if m.seg != 0 {
			_ = m.uc.SetDeadline(time.Now().Add(2 * time.Second))
			det := m.detBuf[:]
			det[0] = m.shmOpcode
			det[1] = 2 // Detach
			binary.LittleEndian.PutUint16(det[2:4], 2)
			binary.LittleEndian.PutUint32(det[4:8], m.seg)
			_, _ = m.uc.Write(det)
			_ = m.syncRoundTrip()
		}
		if err := m.uc.Close(); err != nil {
			firstErr = err
		}
	}
	if m.data != nil {
		if err := syscall.Munmap(m.data); err != nil && firstErr == nil {
			firstErr = err
		}
		m.data = nil
	}
	if m.fd >= 0 {
		if err := syscall.Close(m.fd); err != nil && firstErr == nil {
			firstErr = err
		}
		m.fd = -1
	}
	return firstErr
}

func parseLocalDisplay(display string) (int, error) {
	if !strings.HasPrefix(display, ":") {
		return 0, fmt.Errorf("non-local display %q unsupported for memfd AttachFd", display)
	}
	rest := display[1:]
	if dot := strings.IndexByte(rest, '.'); dot >= 0 {
		rest = rest[:dot]
	}
	n, err := strconv.Atoi(rest)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("invalid display %q", display)
	}
	return n, nil
}

func readXauthCookie(authorityPath string, dispNum int) ([]byte, error) {
	if authorityPath == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(authorityPath)
	if err != nil {
		return nil, err
	}
	dispStr := strconv.Itoa(dispNum)
	r := bytes.NewReader(raw)
	readField := func() ([]byte, error) {
		var n uint16
		if err := binary.Read(r, binary.BigEndian, &n); err != nil {
			return nil, err
		}
		b := make([]byte, n)
		if _, err := io.ReadFull(r, b); err != nil {
			return nil, err
		}
		return b, nil
	}
	for r.Len() > 0 {
		var family uint16
		if err := binary.Read(r, binary.BigEndian, &family); err != nil {
			break
		}
		_, err1 := readField() // address
		num, err2 := readField()
		name, err3 := readField()
		data, err4 := readField()
		if err1 != nil || err2 != nil || err3 != nil || err4 != nil {
			break
		}
		if string(name) != authProtocol {
			continue
		}
		if (len(num) == 0 || string(num) == dispStr) && (family == 0xffff || family == 256 || len(num) > 0) {
			return data, nil
		}
	}
	return nil, nil
}

// CaptureDelta describes the result of a persistent CaptureSession poll.
// Image points to the session's reusable mirror buffer and stays valid until the next CaptureDelta or Close call.
type CaptureDelta struct {
	Changed          bool
	Rects            []image.Rectangle
	Image            *image.RGBA
	NonUniformPixels bool
}

// CaptureSession maintains a persistent X11 connection, reusable shared-memory buffer
// (MIT-SHM 1.2 sealed memfd -> SysV 0600+IPC_RMID -> GetImage fallback), and race-free
// DAMAGE + XFixes region subtraction so idle frames cost ~0 ms and changed frames read only dirty rects.
type CaptureSession struct {
	mu      sync.Mutex
	conn    *xgb.Conn
	root    xproto.Window
	w, h    int
	pf      x11PixelFormat
	backend string

	memfd *memfdSHMClient

	sysvSeg  mshm.Seg
	sysvData []byte
	sysvOpen bool

	hasDamage        bool
	dmg              damage.Damage
	parts            xfixes.Region
	seeded           bool
	mirrorRefRGB     uint32
	mirrorNonUniform bool

	mirror *image.RGBA
	closed bool
}

// OpenCaptureSession connects to display (defaulting to $DISPLAY) with authorityPath (defaulting to $XAUTHORITY).
func OpenCaptureSession(display, authorityPath string) (*CaptureSession, error) {
	if display == "" {
		display = os.Getenv("DISPLAY")
	}
	if authorityPath == "" {
		authorityPath = os.Getenv("XAUTHORITY")
	}
	if display == "" {
		return nil, errors.New("missing X11 display")
	}
	// xgb.NewConnDisplay reads XAUTHORITY from the environment; connect directly when an explicit path differs.
	var (
		conn *xgb.Conn
		err  error
	)
	if authorityPath != "" && authorityPath != os.Getenv("XAUTHORITY") {
		dispNum, derr := parseLocalDisplay(display)
		if derr != nil {
			return nil, derr
		}
		cookie, cerr := readXauthCookie(authorityPath, dispNum)
		if cerr != nil {
			return nil, cerr
		}
		sock := fmt.Sprintf("/tmp/.X11-unix/X%d", dispNum)
		nc, nerr := net.Dial("unix", sock)
		if nerr != nil {
			nc, nerr = net.Dial("unix", "@"+sock)
		}
		if nerr != nil {
			return nil, fmt.Errorf("connect to X11 display %s: %w", display, nerr)
		}
		if len(cookie) > 0 {
			conn, err = xgb.NewConnNetWithCookieHex(nc, fmt.Sprintf("%x", cookie))
		} else {
			conn, err = xgb.NewConnNet(nc)
		}
		if err != nil {
			_ = nc.Close()
			return nil, err
		}
	} else {
		conn, err = xgb.NewConnDisplay(display)
		if err != nil {
			return nil, fmt.Errorf("connect to X11 display %s: %w", display, err)
		}
	}

	setup := xproto.Setup(conn)
	scr := setup.DefaultScreen(conn)
	w, h := int(scr.WidthInPixels), int(scr.HeightInPixels)
	if rw, rh, rerr := queryRandRSize(conn, scr.Root); rerr == nil && rw > 0 && rh > 0 {
		w, h = rw, rh
	}
	if w <= 0 || h <= 0 || uint64(w)*uint64(h)*4 > uint64(math.MaxInt32) {
		conn.Close()
		return nil, fmt.Errorf("invalid X11 screen dimensions %dx%d", w, h)
	}
	pf, err := inspectX11PixelFormat(setup, scr)
	if err != nil {
		conn.Close()
		return nil, err
	}
	byteSize := w * h * 4

	s := &CaptureSession{
		conn:   conn,
		root:   scr.Root,
		w:      w,
		h:      h,
		pf:     pf,
		mirror: image.NewRGBA(image.Rect(0, 0, w, h)),
	}

	// Backend fallback chain: MIT-SHM 1.2 sealed memfd -> SysV 0600 (IPC_RMID) -> xproto.GetImage.
	if mc, merr := openMemfdSHMClient(display, authorityPath, byteSize); merr == nil {
		s.memfd = mc
		s.backend = "mit-shm-memfd"
	} else if ext, eerr := xproto.QueryExtension(conn, uint16(len("MIT-SHM")), "MIT-SHM").Reply(); eerr == nil && ext.Present {
		if err := s.initSysV(byteSize); err == nil {
			s.backend = "mit-shm-sysv"
		}
	}
	if s.backend == "" {
		s.backend = "getimage"
	}

	// Enable race-free DAMAGE + XFixes region subtraction when both extensions are present.
	if err := s.initDamage(); err != nil {
		s.hasDamage = false
	}
	return s, nil
}

func (s *CaptureSession) initSysV(byteSize int) error {
	if err := mshm.Init(s.conn); err != nil {
		return err
	}
	seg, err := mshm.NewSegId(s.conn)
	if err != nil {
		return err
	}
	shmID, err := shm.Get(shm.IPC_PRIVATE, byteSize, shm.IPC_CREAT|0o600)
	if err != nil {
		return err
	}
	attached := false
	defer func() {
		if !attached {
			_ = shm.Rm(shmID)
		}
	}()
	data, err := shm.At(shmID, 0, 0)
	if err != nil {
		return err
	}
	if err := mshm.AttachChecked(s.conn, seg, uint32(shmID), false).Check(); err != nil {
		_ = shm.Dt(data)
		return err
	}
	attached = true
	if err := shm.Rm(shmID); err != nil {
		_ = mshm.DetachChecked(s.conn, seg).Check()
		_ = shm.Dt(data)
		return err
	}
	s.sysvSeg = seg
	s.sysvData = data
	s.sysvOpen = true
	return nil
}

func (s *CaptureSession) initDamage() error {
	dExt, err := xproto.QueryExtension(s.conn, uint16(len("DAMAGE")), "DAMAGE").Reply()
	if err != nil || !dExt.Present {
		return errors.New("DAMAGE unavailable")
	}
	fExt, err := xproto.QueryExtension(s.conn, uint16(len("XFIXES")), "XFIXES").Reply()
	if err != nil || !fExt.Present {
		return errors.New("XFIXES unavailable")
	}
	if err := damage.Init(s.conn); err != nil {
		return err
	}
	if _, err := damage.QueryVersion(s.conn, 1, 1).Reply(); err != nil {
		return err
	}
	if err := xfixes.Init(s.conn); err != nil {
		return err
	}
	if _, err := xfixes.QueryVersion(s.conn, 5, 0).Reply(); err != nil {
		return err
	}
	dmg, err := damage.NewDamageId(s.conn)
	if err != nil {
		return err
	}
	if err := damage.CreateChecked(s.conn, dmg, xproto.Drawable(s.root), damage.ReportLevelNonEmpty).Check(); err != nil {
		return err
	}
	parts, err := xfixes.NewRegionId(s.conn)
	if err != nil {
		_ = damage.DestroyChecked(s.conn, dmg).Check()
		return err
	}
	if err := xfixes.CreateRegionChecked(s.conn, parts, nil).Check(); err != nil {
		_ = damage.DestroyChecked(s.conn, dmg).Check()
		return err
	}
	s.dmg = dmg
	s.parts = parts
	s.hasDamage = true
	return nil
}

func (s *CaptureSession) Width() int      { return s.w }
func (s *CaptureSession) Height() int     { return s.h }
func (s *CaptureSession) Backend() string { return s.backend }

func (s *CaptureSession) grabRect(rect image.Rectangle) ([]byte, error) {
	need := rect.Dx() * rect.Dy() * 4
	if s.memfd != nil {
		return s.memfd.getImage(xproto.Drawable(s.root), rect)
	}
	if s.sysvOpen {
		if _, err := mshm.GetImage(s.conn, xproto.Drawable(s.root), int16(rect.Min.X), int16(rect.Min.Y),
			uint16(rect.Dx()), uint16(rect.Dy()), 0xffffffff, xproto.ImageFormatZPixmap, s.sysvSeg, 0).Reply(); err != nil {
			return nil, err
		}
		return s.sysvData[:need], nil
	}
	rep, err := xproto.GetImage(s.conn, xproto.ImageFormatZPixmap, xproto.Drawable(s.root),
		int16(rect.Min.X), int16(rect.Min.Y), uint16(rect.Dx()), uint16(rect.Dy()), 0xffffffff).Reply()
	if err != nil {
		return nil, err
	}
	if len(rep.Data) < need {
		return nil, fmt.Errorf("short GetImage reply: got %d, want %d", len(rep.Data), need)
	}
	return rep.Data[:need], nil
}

// coalesceRects clamps rects to bounds and merges overlapping or nearby rectangles
// to cut X11 GetImage round-trips (collapsing to a single bounding box if > maxRects remain).
func coalesceRects(raw []image.Rectangle, bounds image.Rectangle, maxRects int) []image.Rectangle {
	if len(raw) == 0 || bounds.Empty() {
		return nil
	}
	out := make([]image.Rectangle, 0, len(raw))
	for _, r := range raw {
		clamped := r.Intersect(bounds)
		if !clamped.Empty() {
			out = append(out, clamped)
		}
	}
	if len(out) <= 1 {
		return out
	}

	const gap = 4
	const wasteBudget = 4096
	merged := true
	for merged {
		merged = false
		for i := 0; i < len(out); i++ {
			a := out[i]
			aArea := int64(a.Dx()) * int64(a.Dy())
			for j := i + 1; j < len(out); {
				b := out[j]
				near := a.Min.X-gap <= b.Max.X && b.Min.X-gap <= a.Max.X &&
					a.Min.Y-gap <= b.Max.Y && b.Min.Y-gap <= a.Max.Y
				u := a.Union(b)
				uArea := int64(u.Dx()) * int64(u.Dy())
				bArea := int64(b.Dx()) * int64(b.Dy())
				if near || uArea <= aArea+bArea+wasteBudget {
					a = u
					aArea = uArea
					out[i] = a
					out = append(out[:j], out[j+1:]...)
					merged = true
					continue
				}
				j++
			}
		}
	}
	if maxRects > 0 && len(out) > maxRects {
		bb := out[0]
		for _, r := range out[1:] {
			bb = bb.Union(r)
		}
		return []image.Rectangle{bb}
	}
	return out
}

// CaptureDelta atomically subtracts accumulated DAMAGE into an XFixes region and fetches only changed rectangles.
// Because Subtract(dmg, 0, parts) runs atomically before FetchRegion.Reply(), concurrent draws during GetImage
// stay recorded in dmg and cannot be lost.
func (s *CaptureSession) CaptureDelta(ctx context.Context, forceFull bool) (CaptureDelta, error) {
	if err := ctx.Err(); err != nil {
		return CaptureDelta{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return CaptureDelta{}, errors.New("capture session closed")
	}
	if s.memfd != nil {
		if deadline, ok := ctx.Deadline(); ok {
			s.memfd.setDeadline(deadline)
			defer s.memfd.setDeadline(time.Time{})
		}
	}
	fullRect := image.Rect(0, 0, s.w, s.h)

	if !s.seeded || forceFull || !s.hasDamage {
		if s.hasDamage {
			// Clear damage BEFORE grabbing the full frame so mutations during GetImage trigger the next delta.
			_ = damage.SubtractChecked(s.conn, s.dmg, 0, s.parts).Check()
		}
		raw, err := s.grabRect(fullRect)
		if err != nil {
			return CaptureDelta{}, err
		}
		nonUniform := swizzleFormatAndProbeUniform(raw, s.mirror, s.w, s.h, s.pf)
		s.seeded = true
		s.mirrorRefRGB = binary.LittleEndian.Uint32(s.mirror.Pix[0:4]) & 0x00ffffff
		s.mirrorNonUniform = nonUniform
		s.drainEvents()
		return CaptureDelta{
			Changed:          true,
			Rects:            []image.Rectangle{fullRect},
			Image:            s.mirror,
			NonUniformPixels: nonUniform,
		}, nil
	}

	s.drainEvents()
	if err := damage.SubtractChecked(s.conn, s.dmg, 0, s.parts).Check(); err != nil {
		return CaptureDelta{}, fmt.Errorf("damage subtract: %w", err)
	}
	region, err := xfixes.FetchRegion(s.conn, s.parts).Reply()
	if err != nil {
		return CaptureDelta{}, fmt.Errorf("xfixes fetch region: %w", err)
	}
	if len(region.Rectangles) == 0 {
		return CaptureDelta{Changed: false, Image: s.mirror, NonUniformPixels: s.mirrorNonUniform}, nil
	}
	rawRects := make([]image.Rectangle, 0, len(region.Rectangles))
	for _, r := range region.Rectangles {
		rawRects = append(rawRects, image.Rect(int(r.X), int(r.Y), int(r.X)+int(r.Width), int(r.Y)+int(r.Height)))
	}
	rects := coalesceRects(rawRects, fullRect, 16)
	if len(rects) == 0 {
		return CaptureDelta{Changed: false, Image: s.mirror, NonUniformPixels: s.mirrorNonUniform}, nil
	}

	anyDiffRef := false
	anyLocalNonUniform := false
	touchedOrigin := false
	for _, rect := range rects {
		if err := ctx.Err(); err != nil {
			return CaptureDelta{}, err
		}
		raw, err := s.grabRect(rect)
		if err != nil {
			return CaptureDelta{}, err
		}
		diffRef, localNU := swizzleRectIntoFormat(raw, s.mirror, rect, s.pf, s.mirrorRefRGB)
		if diffRef {
			anyDiffRef = true
		}
		if localNU {
			anyLocalNonUniform = true
		}
		if rect.Min.X == 0 && rect.Min.Y == 0 {
			touchedOrigin = true
		}
	}
	if touchedOrigin {
		s.mirrorRefRGB = binary.LittleEndian.Uint32(s.mirror.Pix[0:4]) & 0x00ffffff
	}
	// Incremental uniformity tracking: avoid scanning the entire framebuffer on tiny dirty rects.
	if anyLocalNonUniform {
		s.mirrorNonUniform = true
	} else if !s.mirrorNonUniform {
		if anyDiffRef || touchedOrigin {
			s.mirrorNonUniform = anyDiffRef
			if touchedOrigin {
				s.mirrorNonUniform = probeUniformRGBA(s.mirror)
			}
		}
	} else if !anyDiffRef {
		// Previously non-uniform image received a uniform rect matching refRGB; re-verify in case it erased the last differing pixel.
		s.mirrorNonUniform = probeUniformRGBA(s.mirror)
	}
	return CaptureDelta{
		Changed:          true,
		Rects:            rects,
		Image:            s.mirror,
		NonUniformPixels: s.mirrorNonUniform,
	}, nil
}

// WritePNG captures changes via CaptureDelta and writes PNG atomically only when forceFull || delta.Changed.
func (s *CaptureSession) WritePNG(ctx context.Context, path string, forceFull bool) (CaptureResult, CaptureDelta, error) {
	delta, err := s.CaptureDelta(ctx, forceFull)
	if err != nil {
		return CaptureResult{}, delta, err
	}
	if !delta.Changed {
		return CaptureResult{
			Width:            s.w,
			Height:           s.h,
			Backend:          s.backend,
			NonUniformPixels: delta.NonUniformPixels,
		}, delta, nil
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return CaptureResult{}, delta, err
	}
	if err := validateOutputPath(absPath); err != nil {
		return CaptureResult{}, delta, err
	}
	sha, written, err := atomicWritePNG(absPath, delta.Image)
	if err != nil {
		return CaptureResult{}, delta, err
	}
	return CaptureResult{
		Path:             absPath,
		Width:            s.w,
		Height:           s.h,
		Backend:          s.backend,
		NonUniformPixels: delta.NonUniformPixels,
		SHA256:           sha,
		Bytes:            written,
	}, delta, nil
}

func (s *CaptureSession) drainEvents() {
	for {
		ev, err := s.conn.PollForEvent()
		if ev == nil && err == nil {
			return
		}
	}
}

func (s *CaptureSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	var firstErr error
	if s.memfd != nil {
		if err := s.memfd.Close(); err != nil {
			firstErr = err
		}
		s.memfd = nil
	}
	if s.hasDamage {
		_ = xfixes.DestroyRegionChecked(s.conn, s.parts).Check()
		_ = damage.DestroyChecked(s.conn, s.dmg).Check()
		s.hasDamage = false
	}
	if s.sysvOpen {
		_ = mshm.DetachChecked(s.conn, s.sysvSeg).Check()
		_ = shm.Dt(s.sysvData)
		s.sysvOpen = false
	}
	if s.conn != nil {
		s.conn.Close()
		s.conn = nil
	}
	return firstErr
}
