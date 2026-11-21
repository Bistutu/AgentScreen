package x11

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"

	"sideframe.dev/platforms/internal/geometry"
)

type Lease struct {
	Display string        `json:"display"`
	Size    geometry.Size `json:"size"`
	Backend string        `json:"backend"`

	authority string
}

func Run(ctx context.Context, size geometry.Size, args []string, onReady func(Lease)) (int, error) {
	// On Linux, Pdeathsig belongs to the thread that launched the child.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	path, err := exec.LookPath("Xvfb")
	if err != nil {
		return 1, fmt.Errorf("install Xvfb before starting a virtual desktop: %w", err)
	}
	folder, err := os.MkdirTemp("", "sideframe-x11-")
	if err != nil {
		return 1, err
	}
	defer os.RemoveAll(folder)
	authority := filepath.Join(folder, "authority")
	cookie, err := Authority()
	if err != nil {
		return 1, err
	}
	if err := os.WriteFile(authority, cookie, 0o600); err != nil {
		return 1, err
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		return 1, err
	}
	defer reader.Close()
	server := exec.Command(path, "-displayfd", "3", "-screen", "0", size.String()+"x24",
		"-nolisten", "tcp", "-auth", authority, "-noreset")
	server.ExtraFiles = []*os.File{writer}
	server.Stderr = os.Stderr
	server.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := server.Start(); err != nil {
		writer.Close()
		return 1, err
	}
	writer.Close()
	serverDone := wait(server)
	defer stop(server, serverDone, false)

	if err := reader.SetReadDeadline(time.Now().Add(6 * time.Second)); err != nil {
		return 1, err
	}
	number, err := bufio.NewReaderSize(reader, 64).ReadString('\n')
	if err != nil {
		return 1, fmt.Errorf("Xvfb did not become ready: %w", err)
	}
	number = strings.TrimSpace(number)
	if slot, err := strconv.Atoi(number); err != nil || slot < 0 || slot > 65535 {
		return 1, fmt.Errorf("invalid display number from Xvfb")
	}
	if err := ctx.Err(); err != nil {
		return deadlineCode(err), err
	}
	lease := Lease{Display: ":" + number, Size: size, Backend: "xvfb", authority: authority}

	command := exec.Command(args[0], args[1:]...)
	command.Env = lease.environment()
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Start(); err != nil {
		return 1, err
	}
	onReady(lease)
	commandDone := wait(command)
	select {
	case err := <-commandDone:
		// Any browser helpers still in the command group belong to this lease.
		_ = syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if err == nil {
			return 0, nil
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			if status, ok := exit.ProcessState.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				return 128 + int(status.Signal()), nil
			}
			return exit.ExitCode(), nil
		}
		return 1, err
	case err := <-serverDone:
		stop(command, commandDone, true)
		return 1, fmt.Errorf("Xvfb stopped during the session: %v", err)
	case <-ctx.Done():
		stop(command, commandDone, true)
		return deadlineCode(ctx.Err()), ctx.Err()
	}
}

func deadlineCode(err error) int {
	if errors.Is(err, context.DeadlineExceeded) {
		return 124
	}
	return 130
}

func (lease Lease) environment() []string {
	replace := map[string]string{
		"DISPLAY": lease.Display, "XAUTHORITY": lease.authority,
		"SIDEFRAME_X11_DISPLAY": lease.Display, "SIDEFRAME_X11_AUTHORITY": lease.authority,
		"WAYLAND_DISPLAY": "", "XDG_SESSION_TYPE": "x11",
	}
	env := make([]string, 0, len(os.Environ())+len(replace))
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if _, overwritten := replace[key]; !overwritten {
			env = append(env, value)
		}
	}
	for key, value := range replace {
		env = append(env, key+"="+value)
	}
	return env
}

func wait(process *exec.Cmd) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- process.Wait()
		close(done)
	}()
	return done
}

func stop(process *exec.Cmd, done <-chan error, group bool) {
	select {
	case <-done:
		return
	default:
	}
	target := process.Process.Pid
	if group {
		target = -target
	}
	_ = syscall.Kill(target, syscall.SIGTERM)
	timer := time.NewTimer(750 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
		if group {
			_ = syscall.Kill(target, syscall.SIGKILL)
		}
	case <-timer.C:
		_ = syscall.Kill(target, syscall.SIGKILL)
		<-done
	}
}
