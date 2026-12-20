package x11

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gen2brain/shm"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/randr"
	mshm "github.com/jezek/xgb/shm"
	"github.com/jezek/xgb/xproto"
)

// CaptureResult describes a saved X11 screenshot without transferring pixel buffers over JSON.
type CaptureResult struct {
	Path             string `json:"path"`
	Width            int    `json:"width"`
	Height           int    `json:"height"`
	Backend          string `json:"backend"`
	NonUniformPixels bool   `json:"nonUniformPixels"`
}

// Screenshot captures the leased X11 root window using pure-Go MIT-SHM (0600 perms, immediate IPC_RMID)
// with automatic xproto.GetImage fallback, eliminating any external ImageMagick dependency.
func Screenshot(ctx context.Context, path string) error {
	_, err := Capture(ctx, path)
	return err
}

// Capture captures the leased X11 root window to path and returns metadata including non-uniformity check.
func Capture(ctx context.Context, path string) (CaptureResult, error) {
	display, authority := os.Getenv("AGENTSCREEN_X11_DISPLAY"), os.Getenv("AGENTSCREEN_X11_AUTHORITY")
	if display == "" || authority == "" || display != os.Getenv("DISPLAY") || authority != os.Getenv("XAUTHORITY") {
		return CaptureResult{}, fmt.Errorf("run screenshot inside an AgentScreen X11 lease")
	}
	return captureDisplay(ctx, display, path)
}

func captureDisplay(ctx context.Context, display, path string) (CaptureResult, error) {
	if err := ctx.Err(); err != nil {
		return CaptureResult{}, err
	}
	absPath, err := filepath.Abs(path)
	if err != nil {
		return CaptureResult{}, err
	}
	if err := validateOutputPath(absPath); err != nil {
		return CaptureResult{}, err
	}
	conn, err := xgb.NewConnDisplay(display)
	if err != nil {
		return CaptureResult{}, fmt.Errorf("connect to X11 display %s: %w", display, err)
	}
	stopWatch := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			conn.Close()
		case <-stopWatch:
		}
	}()
	defer func() {
		close(stopWatch)
		conn.Close()
	}()

	setup := xproto.Setup(conn)
	scr := setup.DefaultScreen(conn)
	w, h := int(scr.WidthInPixels), int(scr.HeightInPixels)
	if rw, rh, err := queryRandRSize(conn, scr.Root); err == nil && rw > 0 && rh > 0 {
		w, h = rw, rh
	}
	if w <= 0 || h <= 0 {
		return CaptureResult{}, fmt.Errorf("invalid X11 screen dimensions %dx%d", w, h)
	}
	if err := ctx.Err(); err != nil {
		return CaptureResult{}, err
	}

	msb := setup.ImageByteOrder == xproto.ImageOrderMSBFirst
	raw, backend, err := captureRootPixels(conn, scr.Root, w, h)
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return CaptureResult{}, ctxErr
		}
		return CaptureResult{}, err
	}
	if len(raw) < w*h*4 {
		return CaptureResult{}, fmt.Errorf("unexpected X11 image buffer size: got %d, want at least %d", len(raw), w*h*4)
	}

	img := image.NewRGBA(image.Rect(0, 0, w, h))
	nonUniform := swizzleAndProbeUniform(raw, img, w, h, msb)

	var buf bytes.Buffer
	encoder := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := encoder.Encode(&buf, img); err != nil {
		return CaptureResult{}, fmt.Errorf("encode screenshot PNG: %w", err)
	}
	pngBytes := buf.Bytes()
	if err := verifyPNGHeader(pngBytes, w, h); err != nil {
		return CaptureResult{}, err
	}
	if err := atomicWriteFile(absPath, pngBytes); err != nil {
		return CaptureResult{}, err
	}
	return CaptureResult{
		Path:             absPath,
		Width:            w,
		Height:           h,
		Backend:          backend,
		NonUniformPixels: nonUniform,
	}, nil
}

func validateOutputPath(absPath string) error {
	parent := filepath.Dir(absPath)
	parentInfo, err := os.Stat(parent)
	if err != nil {
		return fmt.Errorf("output directory is not accessible: %w", err)
	}
	if !parentInfo.IsDir() {
		return fmt.Errorf("output parent path is not a directory: %s", parent)
	}
	if info, err := os.Lstat(absPath); err == nil && info.IsDir() {
		return fmt.Errorf("output path is a directory: %s", absPath)
	}
	return nil
}

func queryRandRSize(conn *xgb.Conn, root xproto.Window) (int, int, error) {
	ext, err := xproto.QueryExtension(conn, uint16(len("RANDR")), "RANDR").Reply()
	if err != nil || !ext.Present {
		return 0, 0, fmt.Errorf("RANDR unavailable")
	}
	if err := randr.Init(conn); err != nil {
		return 0, 0, err
	}
	res, err := randr.GetScreenResourcesCurrent(conn, root).Reply()
	if err != nil {
		return 0, 0, err
	}
	for _, crtc := range res.Crtcs {
		info, err := randr.GetCrtcInfo(conn, crtc, res.ConfigTimestamp).Reply()
		if err == nil && info.Width > 0 && info.Height > 0 {
			return int(info.Width), int(info.Height), nil
		}
	}
	return 0, 0, fmt.Errorf("no active RANDR CRTC")
}

func captureRootPixels(conn *xgb.Conn, root xproto.Window, w, h int) ([]byte, string, error) {
	if ext, err := xproto.QueryExtension(conn, uint16(len("MIT-SHM")), "MIT-SHM").Reply(); err == nil && ext.Present {
		if data, err := captureWithMITSHM(conn, root, w, h); err == nil {
			return data, "mit-shm", nil
		}
	}
	reply, err := xproto.GetImage(conn, xproto.ImageFormatZPixmap, xproto.Drawable(root), 0, 0, uint16(w), uint16(h), 0xffffffff).Reply()
	if err != nil {
		return nil, "", fmt.Errorf("capture X11 root window via GetImage: %w", err)
	}
	return reply.Data, "getimage", nil
}

// captureWithMITSHM copies the root window pixels via a private 0600 SysV shared-memory segment.
// IPC_RMID is called immediately after AttachChecked so even SIGKILL cannot leak the segment.
func captureWithMITSHM(conn *xgb.Conn, root xproto.Window, w, h int) ([]byte, error) {
	if err := mshm.Init(conn); err != nil {
		return nil, err
	}
	seg, err := mshm.NewSegId(conn)
	if err != nil {
		return nil, err
	}
	byteSize := w * h * 4
	shmID, err := shm.Get(shm.IPC_PRIVATE, byteSize, shm.IPC_CREAT|0o600)
	if err != nil {
		return nil, fmt.Errorf("shmget: %w", err)
	}
	attached := false
	defer func() {
		if !attached {
			_ = shm.Rm(shmID)
		}
	}()
	data, err := shm.At(shmID, 0, 0)
	if err != nil {
		return nil, fmt.Errorf("shmat: %w", err)
	}
	if err := mshm.AttachChecked(conn, seg, uint32(shmID), false).Check(); err != nil {
		_ = shm.Dt(data)
		return nil, fmt.Errorf("MIT-SHM attach: %w", err)
	}
	attached = true
	if err := shm.Rm(shmID); err != nil {
		_ = mshm.DetachChecked(conn, seg).Check()
		_ = shm.Dt(data)
		return nil, fmt.Errorf("shmctl IPC_RMID: %w", err)
	}
	defer func() {
		_ = mshm.DetachChecked(conn, seg).Check()
		_ = shm.Dt(data)
	}()
	if _, err := mshm.GetImage(conn, xproto.Drawable(root), 0, 0, uint16(w), uint16(h), 0xffffffff, xproto.ImageFormatZPixmap, seg, 0).Reply(); err != nil {
		return nil, fmt.Errorf("MIT-SHM GetImage: %w", err)
	}
	out := make([]byte, byteSize)
	copy(out, data[:byteSize])
	return out, nil
}

func swizzleAndProbeUniform(src []byte, dst *image.RGBA, w, h int, msb bool) bool {
	stride := w * 4
	nonUniform := false
	var r0, g0, b0 byte
	hasRef := false
	for y := 0; y < h; y++ {
		srow := src[y*stride : (y+1)*stride]
		drow := dst.Pix[y*dst.Stride : y*dst.Stride+stride]
		if msb {
			for i := 0; i < stride; i += 4 {
				r, g, b := srow[i+1], srow[i+2], srow[i+3]
				drow[i], drow[i+1], drow[i+2], drow[i+3] = r, g, b, 0xff
				if !nonUniform {
					if !hasRef {
						r0, g0, b0, hasRef = r, g, b, true
					} else if r != r0 || g != g0 || b != b0 {
						nonUniform = true
					}
				}
			}
		} else {
			for i := 0; i < stride; i += 4 {
				r, g, b := srow[i+2], srow[i+1], srow[i]
				drow[i], drow[i+1], drow[i+2], drow[i+3] = r, g, b, 0xff
				if !nonUniform {
					if !hasRef {
						r0, g0, b0, hasRef = r, g, b, true
					} else if r != r0 || g != g0 || b != b0 {
						nonUniform = true
					}
				}
			}
		}
	}
	return nonUniform
}

func verifyPNGHeader(data []byte, wantW, wantH int) error {
	const sig = "\x89PNG\r\n\x1a\n"
	if len(data) < 24 || string(data[:8]) != sig || string(data[12:16]) != "IHDR" {
		return fmt.Errorf("encoded screenshot failed PNG signature verification")
	}
	gotW := int(binary.BigEndian.Uint32(data[16:20]))
	gotH := int(binary.BigEndian.Uint32(data[20:24]))
	if gotW != wantW || gotH != wantH {
		return fmt.Errorf("encoded screenshot dimensions %dx%d do not match display %dx%d", gotW, gotH, wantW, wantH)
	}
	return nil
}

func atomicWriteFile(absPath string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(absPath), ".agentscreen-png-*")
	if err != nil {
		return err
	}
	tempName := temp.Name()
	defer os.Remove(tempName)

	if _, err := temp.Write(data); err != nil {
		_ = temp.Close()
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	// Match standard file creation mode (0644 &^ umask) without mutating process-wide umask.
	_ = os.Chmod(tempName, 0o644 &^ readProcessUmask())
	return os.Rename(tempName, absPath)
}

func readProcessUmask() os.FileMode {
	raw, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0o022
	}
	for _, line := range strings.Split(string(raw), "\n") {
		if value, ok := strings.CutPrefix(line, "Umask:"); ok {
			parsed, err := strconv.ParseUint(strings.TrimSpace(value), 8, 32)
			if err == nil {
				return os.FileMode(parsed & 0o777)
			}
		}
	}
	return 0o022
}
