//go:build !windows

package mcp

import (
	"os/exec"
	"syscall"
	"time"
)

// configureProcessGroup isolates the child command in its own process group so timeouts
// and cancellations terminate grandchildren cleanly without leaving orphaned processes.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.WaitDelay = 2 * time.Second
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// Negative PID targets the entire process group created by Setpgid.
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}
