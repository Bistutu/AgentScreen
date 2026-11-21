package x11

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

func Screenshot(ctx context.Context, path string) error {
	display, authority := os.Getenv("SIDEFRAME_X11_DISPLAY"), os.Getenv("SIDEFRAME_X11_AUTHORITY")
	if display == "" || authority == "" || display != os.Getenv("DISPLAY") || authority != os.Getenv("XAUTHORITY") {
		return fmt.Errorf("run screenshot inside a Sideframe X11 lease")
	}
	path, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(path), ".sideframe-png-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())

	capture := exec.CommandContext(ctx, "import", "-window", "root", "png:-")
	capture.Stdout, capture.Stderr = temp, os.Stderr
	captureErr := capture.Run()
	closeErr := temp.Close()
	if captureErr != nil {
		return fmt.Errorf("capture the X11 workspace with ImageMagick: %w", captureErr)
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(temp.Name(), path)
}
