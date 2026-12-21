package x11

import (
	"bytes"
	"context"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/platforms/internal/geometry"
	"github.com/jezek/xgb"
	"github.com/jezek/xgb/xproto"
)

func countOpenFDs(t *testing.T) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Fatalf("readdir /proc/self/fd: %v", err)
	}
	return len(ents)
}

func TestMemfdSealsAndFDStability(t *testing.T) {
	baseFDs := countOpenFDs(t)
	for i := 0; i < 50; i++ {
		fd, data, err := createSealedMemfd("agentscreen-test", 4096)
		if err != nil {
			t.Fatalf("iter %d createSealedMemfd: %v", i, err)
		}
		seals, err := getMemfdSeals(fd)
		if err != nil {
			_ = syscall.Munmap(data)
			_ = syscall.Close(fd)
			t.Fatalf("iter %d getMemfdSeals: %v", i, err)
		}
		if seals&requiredMemfdSeals != requiredMemfdSeals {
			_ = syscall.Munmap(data)
			_ = syscall.Close(fd)
			t.Fatalf("iter %d seals = %#x, missing required bits %#x", i, seals, requiredMemfdSeals)
		}
		// F_SEAL_SHRINK / F_SEAL_GROW must reject resizing attempts.
		if err := syscall.Ftruncate(fd, 8192); err == nil {
			_ = syscall.Munmap(data)
			_ = syscall.Close(fd)
			t.Fatalf("iter %d sealed memfd allowed ftruncate grow", i)
		}
		if err := syscall.Munmap(data); err != nil {
			t.Fatalf("iter %d munmap: %v", i, err)
		}
		if err := syscall.Close(fd); err != nil {
			t.Fatalf("iter %d close: %v", i, err)
		}
	}
	afterFDs := countOpenFDs(t)
	if afterFDs != baseFDs {
		t.Fatalf("FD leak across 50 memfd cycles: before=%d after=%d", baseFDs, afterFDs)
	}
}

func TestCaptureSessionIdleAndAlternateCornerParity(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	var testErr error
	code, err := Run(ctx, geometry.Size{Width: 641, Height: 481}, []string{"sh", "-c", "sleep 2"}, func(lease Lease) {
		t.Setenv("DISPLAY", lease.Display)
		t.Setenv("XAUTHORITY", lease.authority)

		sess, oerr := OpenCaptureSession(lease.Display, lease.authority)
		if oerr != nil {
			testErr = oerr
			return
		}
		defer sess.Close()
		if !sess.hasDamage {
			t.Log("DAMAGE/XFixes unavailable, skipping delta assertions")
			return
		}
		t.Logf("CaptureSession backend=%s size=%dx%d", sess.Backend(), sess.Width(), sess.Height())

		// Initial seed capture must report Changed=true.
		d0, cerr := sess.CaptureDelta(ctx, false)
		if cerr != nil {
			testErr = cerr
			return
		}
		if !d0.Changed {
			t.Errorf("initial seed CaptureDelta returned Changed=false")
			return
		}

		// 0% idle poll must report Changed=false with zero rects.
		dIdle, cerr := sess.CaptureDelta(ctx, false)
		if cerr != nil {
			testErr = cerr
			return
		}
		if dIdle.Changed || len(dIdle.Rects) != 0 {
			t.Errorf("idle poll reported change: changed=%v rects=%v", dIdle.Changed, dIdle.Rects)
			return
		}

		// Open painter connection and rapidly mutate alternating corners!
		pconn, perr := xgb.NewConnDisplay(lease.Display)
		if perr != nil {
			testErr = perr
			return
		}
		defer pconn.Close()
		scr := xproto.Setup(pconn).DefaultScreen(pconn)
		gc, _ := xproto.NewGcontextId(pconn)
		if gerr := xproto.CreateGCChecked(pconn, gc, xproto.Drawable(scr.Root), 0, nil).Check(); gerr != nil {
			testErr = gerr
			return
		}
		defer xproto.FreeGC(pconn, gc)

		corners := []struct {
			x, y int16
			col  uint32
		}{
			{0, 0, 0xE63946},
			{int16(scr.WidthInPixels - 40), 0, 0x2A9D8F},
			{0, int16(scr.HeightInPixels - 40), 0x457B9D},
			{int16(scr.WidthInPixels - 40), int16(scr.HeightInPixels - 40), 0xE9C46A},
			{200, 150, 0xFF00AA},
		}
		for round, c := range corners {
			xproto.ChangeGC(pconn, gc, xproto.GcForeground, []uint32{c.col})
			xproto.PolyFillRectangle(pconn, xproto.Drawable(scr.Root), gc, []xproto.Rectangle{
				{X: c.x, Y: c.y, Width: 40, Height: 40},
			})
			_, _ = xproto.GetInputFocus(pconn).Reply() // flush draw to X server

			d, derr := sess.CaptureDelta(ctx, false)
			if derr != nil {
				testErr = derr
				return
			}
			if !d.Changed || len(d.Rects) == 0 {
				t.Errorf("round %d missed corner mutation (%d,%d)", round, c.x, c.y)
				return
			}
			// Compare persistent mirror byte-for-byte against fresh full xproto.GetImage!
			rep, gerr := xproto.GetImage(pconn, xproto.ImageFormatZPixmap, xproto.Drawable(scr.Root),
				0, 0, scr.WidthInPixels, scr.HeightInPixels, 0xffffffff).Reply()
			if gerr != nil {
				testErr = gerr
				return
			}
			full := image.NewRGBA(image.Rect(0, 0, int(scr.WidthInPixels), int(scr.HeightInPixels)))
			msb := xproto.Setup(pconn).ImageByteOrder == xproto.ImageOrderMSBFirst
			swizzleAndProbeUniform(rep.Data, full, int(scr.WidthInPixels), int(scr.HeightInPixels), msb)
			if !bytes.Equal(d.Image.Pix, full.Pix) {
				t.Errorf("round %d mirror diverged from full GetImage (rects=%v)", round, d.Rects)
				return
			}
		}

		// WritePNG skips encoding/writing when idle (Path=="").
		pngPath := filepath.Join(t.TempDir(), "delta.png")
		resIdle, d2, werr := sess.WritePNG(ctx, pngPath, false)
		if werr != nil || d2.Changed || resIdle.Path != "" {
			t.Errorf("WritePNG on idle expected no-op, got res=%+v changed=%v err=%v", resIdle, d2.Changed, werr)
			return
		}
		if _, err := os.Stat(pngPath); err == nil {
			t.Errorf("WritePNG created file on idle frame")
			return
		}

		// forceFull=true writes valid PNG with streaming SHA-256.
		resFull, d3, werr := sess.WritePNG(ctx, pngPath, true)
		if werr != nil || !d3.Changed || resFull.SHA256 == "" || resFull.Bytes == 0 {
			t.Errorf("WritePNG forceFull failed: res=%+v changed=%v err=%v", resFull, d3.Changed, werr)
		}
	})
	if code != 0 || err != nil || testErr != nil {
		t.Fatalf("CaptureSession test failed: code=%d err=%v testErr=%v", code, err, testErr)
	}
}

func TestCaptureSessionNoSHMFallbackToGetImage(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	dir := t.TempDir()
	authPath := filepath.Join(dir, "authority")
	cookie, err := Authority()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(authPath, cookie, 0o600); err != nil {
		t.Fatal(err)
	}
	// Start Xvfb with -extension MIT-SHM on a high display number via direct exec.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	cmd := exec.Command("Xvfb", "-displayfd", "3", "-screen", "0", "320x240x24", "-nolisten", "tcp", "-auth", authPath, "-extension", "MIT-SHM")
	cmd.ExtraFiles = []*os.File{w}
	if err := cmd.Start(); err != nil {
		_ = w.Close()
		t.Fatal(err)
	}
	_ = w.Close()
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	disp, err := readDisplayNumber(context.Background(), r, waitSimple(cmd))
	if err != nil {
		t.Fatal(err)
	}
	display := ":" + disp
	t.Setenv("DISPLAY", display)
	t.Setenv("XAUTHORITY", authPath)

	sess, err := OpenCaptureSession(display, authPath)
	if err != nil {
		t.Fatalf("OpenCaptureSession fallback failed: %v", err)
	}
	defer sess.Close()
	if sess.Backend() != "getimage" {
		t.Fatalf("expected getimage fallback without MIT-SHM, got %q", sess.Backend())
	}
	d, err := sess.CaptureDelta(context.Background(), true)
	if err != nil || !d.Changed || d.Image.Bounds().Dx() != 320 || d.Image.Bounds().Dy() != 240 {
		t.Fatalf("fallback CaptureDelta failed: changed=%v err=%v", d.Changed, err)
	}
}
