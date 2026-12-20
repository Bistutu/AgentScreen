package x11

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bistutu/AgentScreen/platforms/internal/geometry"
)

func TestSwizzleAndProbeUniform(t *testing.T) {
	// LSBFirst BGRA: 2x1 uniform black -> nonUniform == false
	dst := image.NewRGBA(image.Rect(0, 0, 2, 1))
	black := make([]byte, 8)
	if swizzleAndProbeUniform(black, dst, 2, 1, false) {
		t.Fatal("uniform black buffer reported non-uniform")
	}

	// LSBFirst BGRA -> RGBA: (#26, #8E, #68) and (#FF, #00, #11)
	lsb := []byte{
		0x68, 0x8E, 0x26, 0x00,
		0x11, 0x00, 0xFF, 0x00,
	}
	if !swizzleAndProbeUniform(lsb, dst, 2, 1, false) {
		t.Fatal("distinct pixels reported uniform")
	}
	if got := dst.Pix[:8]; !bytes.Equal(got, []byte{0x26, 0x8E, 0x68, 0xFF, 0xFF, 0x00, 0x11, 0xFF}) {
		t.Fatalf("LSB swizzle got %v", got)
	}

	// MSBFirst xRGB -> RGBA
	msb := []byte{
		0x00, 0x26, 0x8E, 0x68,
		0x00, 0x26, 0x8E, 0x68,
	}
	if swizzleAndProbeUniform(msb, dst, 2, 1, true) {
		t.Fatal("uniform MSB buffer reported non-uniform")
	}
	if got := dst.Pix[:4]; !bytes.Equal(got, []byte{0x26, 0x8E, 0x68, 0xFF}) {
		t.Fatalf("MSB swizzle got %v", got)
	}
}

func TestVerifyPNGHeaderAndAtomicWrite(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4, 3))); err != nil {
		t.Fatal(err)
	}
	if err := verifyPNGHeader(buf.Bytes(), 4, 3); err != nil {
		t.Fatalf("valid PNG rejected: %v", err)
	}
	if err := verifyPNGHeader(buf.Bytes(), 5, 3); err == nil {
		t.Fatal("mismatched PNG width accepted")
	}
	if err := verifyPNGHeader([]byte("not a png"), 4, 3); err == nil {
		t.Fatal("invalid PNG accepted")
	}

	dir := t.TempDir()
	victim := filepath.Join(dir, "victim.txt")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "out.png")
	if err := os.Symlink(victim, link); err != nil {
		t.Fatal(err)
	}
	if err := atomicWriteFile(link, buf.Bytes()); err != nil {
		t.Fatalf("atomicWriteFile over symlink: %v", err)
	}
	if got, err := os.ReadFile(victim); err != nil || string(got) != "keep" {
		t.Fatalf("symlink target was modified: %q, %v", got, err)
	}
	if err := validateOutputPath(dir); err == nil {
		t.Fatal("directory output path accepted")
	}
}

func TestEnvironmentUnsetsWayland(t *testing.T) {
	t.Setenv("WAYLAND_DISPLAY", "wayland-0")
	t.Setenv("WAYLAND_SOCKET", "99")
	lease := Lease{Display: ":42", authority: "/tmp/auth"}
	for _, entry := range lease.environment() {
		if strings.HasPrefix(entry, "WAYLAND_DISPLAY=") || strings.HasPrefix(entry, "WAYLAND_SOCKET=") {
			t.Fatalf("Wayland env leaked into lease: %s", entry)
		}
	}
}

func TestRunFastFailsMissingProgramAndSIGTERMExitCode(t *testing.T) {
	code, err := Run(context.Background(), geometry.Size{Width: 1280, Height: 720}, []string{"/nonexistent/agentscreen-test-bin"}, nil)
	if code == 0 || err == nil {
		t.Fatalf("expected failure for missing binary, got code=%d err=%v", code, err)
	}
	if got := deadlineCode(WithSignalExitCode(context.Background(), os.Interrupt)); got != 130 {
		t.Fatalf("SIGINT exit code = %d, want 130", got)
	}
	if got := deadlineCode(context.DeadlineExceeded); got != 124 {
		t.Fatalf("TTL exit code = %d, want 124", got)
	}
}

func TestLiveMITSHMAndGetImageFallback(t *testing.T) {
	if _, err := exec.LookPath("Xvfb"); err != nil {
		t.Skip("Xvfb not installed")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "frame.png")
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	var captured CaptureResult
	var capErr error
	code, err := Run(ctx, geometry.Size{Width: 640, Height: 640}, []string{"sh", "-c", "sleep 0.05"}, func(lease Lease) {
		t.Setenv("DISPLAY", lease.Display)
		t.Setenv("XAUTHORITY", lease.authority)
		captured, capErr = captureDisplay(ctx, lease.Display, out)
	})
	if code != 0 || err != nil || capErr != nil {
		t.Fatalf("live capture failed: code=%d err=%v capErr=%v", code, err, capErr)
	}
	if captured.Width != 640 || captured.Height != 640 || captured.Backend != "mit-shm" {
		t.Fatalf("unexpected capture result: %+v", captured)
	}
}
