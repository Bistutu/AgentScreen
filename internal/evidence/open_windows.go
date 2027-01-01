//go:build windows

package evidence

import (
	"fmt"
	"os"
)

func openNoFollow(path string, flag int, perm os.FileMode) (*os.File, error) {
	if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("refusing to open symlink %q", path)
	}
	return os.OpenFile(path, flag, perm)
}
