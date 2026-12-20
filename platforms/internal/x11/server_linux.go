package x11

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/Bistutu/AgentScreen/platforms/internal/geometry"
)

const (
	prSetChildSubreaper = 36
	waitidPPID          = 1
	waitidWExited       = 0x00000004
	waitidWNowait       = 0x01000000
)

type Lease struct {
	Display string        `json:"display"`
	Size    geometry.Size `json:"size"`
	Backend string        `json:"backend"`

	authority string
}

// Run launches an isolated Xvfb display, runs args inside it, and guarantees cleanup on exit, signal, or TTL.
func Run(ctx context.Context, size geometry.Size, args []string, onReady func(Lease)) (int, error) {
	// On Linux, Pdeathsig belongs to the OS thread that forked the child.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// Adopt orphaned grandchildren so we can clean up the entire subtree on exit/signal/TTL.
	_, _, _ = syscall.Syscall(syscall.SYS_PRCTL, prSetChildSubreaper, 1, 0)

	if len(args) == 0 {
		return 2, fmt.Errorf("supply a program to run")
	}
	cmdPath, err := exec.LookPath(args[0])
	if err != nil {
		return 1, fmt.Errorf("program %q not found: %w", args[0], err)
	}
	xvfbPath, err := exec.LookPath("Xvfb")
	if err != nil {
		return 1, fmt.Errorf("install Xvfb before starting a virtual desktop: %w", err)
	}
	folder, err := createLeaseDir()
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

	// Capture Xvfb startup stderr (e.g. xkbcomp warnings) so --json callers see clean metadata on startup.
	var xvfbStderr bytes.Buffer
	server := exec.Command(xvfbPath, "-displayfd", "3", "-screen", "0", size.String()+"x24",
		"-nolisten", "tcp", "-auth", authority, "-noreset")
	server.ExtraFiles = []*os.File{writer}
	server.Stderr = &xvfbStderr
	server.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := server.Start(); err != nil {
		writer.Close()
		return 1, err
	}
	writer.Close()
	serverDone := waitSimple(server)
	defer stopServer(server, serverDone)

	number, err := readDisplayNumber(ctx, reader, serverDone)
	if err != nil {
		if ctxErr := context.Cause(ctx); ctxErr != nil {
			return deadlineCode(ctxErr), ctxErr
		}
		if xvfbStderr.Len() > 0 {
			return 1, fmt.Errorf("Xvfb did not become ready: %w (%s)", err, strings.TrimSpace(xvfbStderr.String()))
		}
		return 1, fmt.Errorf("Xvfb did not become ready: %w", err)
	}
	if err := context.Cause(ctx); err != nil {
		return deadlineCode(err), err
	}

	lease := Lease{Display: ":" + number, Size: size, Backend: "xvfb", authority: authority}
	command := exec.Command(cmdPath, args[1:]...)
	command.Env = lease.environment()
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	command.Stdin, command.Stdout, command.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := command.Start(); err != nil {
		return 1, err
	}
	if onReady != nil {
		onReady(lease)
	}

	pid := command.Process.Pid
	commandExited := waitNoWait(pid)
	var reapOnce sync.Once
	var waitErr error
	reap := func() error {
		reapOnce.Do(func() { waitErr = command.Wait() })
		return waitErr
	}

	select {
	case <-commandExited:
		// Signal the entire process group strictly BEFORE reaping the leader (prevents PGID reuse race).
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		err := reap()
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
		terminateGroup(pid, commandExited, reap)
		return 1, fmt.Errorf("Xvfb stopped during the session: %v", err)
	case <-ctx.Done():
		terminateGroup(pid, commandExited, reap)
		return deadlineCode(context.Cause(ctx)), context.Cause(ctx)
	}
}

func createLeaseDir() (string, error) {
	if runtimeDir := os.Getenv("XDG_RUNTIME_DIR"); runtimeDir != "" {
		if info, err := os.Lstat(runtimeDir); err == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			dir, err := os.MkdirTemp(runtimeDir, "agentscreen-x11-")
			if err == nil {
				_ = os.Chmod(dir, 0o700)
				return dir, nil
			}
		}
	}
	dir, err := os.MkdirTemp("", "agentscreen-x11-")
	if err != nil {
		return "", err
	}
	_ = os.Chmod(dir, 0o700)
	return dir, nil
}

func readDisplayNumber(ctx context.Context, reader *os.File, serverDone <-chan error) (string, error) {
	type result struct {
		line string
		err  error
	}
	ready := make(chan result, 1)
	_ = reader.SetReadDeadline(time.Now().Add(6 * time.Second))
	go func() {
		line, err := bufio.NewReaderSize(reader, 64).ReadString('\n')
		ready <- result{line: line, err: err}
	}()
	select {
	case res := <-ready:
		if res.err != nil {
			return "", res.err
		}
		number := strings.TrimSpace(res.line)
		if slot, err := strconv.Atoi(number); err != nil || slot < 0 || slot > 65535 {
			return "", fmt.Errorf("invalid display number from Xvfb")
		}
		return number, nil
	case err := <-serverDone:
		return "", fmt.Errorf("Xvfb exited before becoming ready: %v", err)
	case <-ctx.Done():
		_ = reader.SetReadDeadline(time.Now())
		return "", ctx.Err()
	}
}

func deadlineCode(err error) int {
	if errors.Is(err, context.DeadlineExceeded) {
		return 124
	}
	if errors.Is(err, errTerminated) {
		return 143
	}
	return 130
}

// ErrTerminated marks clean SIGTERM cancellation so callers return POSIX exit code 143.
var errTerminated = errors.New("terminated by SIGTERM")

// WithSignalExitCode returns a derived context that records whether SIGTERM (143) or SIGINT (130) fired.
func WithSignalExitCode(parent context.Context, sig os.Signal) error {
	if sig == syscall.SIGTERM {
		return fmt.Errorf("%w: %v", errTerminated, sig)
	}
	return fmt.Errorf("interrupted by %v", sig)
}

func (lease Lease) environment() []string {
	replace := map[string]string{
		"DISPLAY":                 lease.Display,
		"XAUTHORITY":              lease.authority,
		"AGENTSCREEN_X11_DISPLAY":   lease.Display,
		"AGENTSCREEN_X11_AUTHORITY": lease.authority,
		"XDG_SESSION_TYPE":        "x11",
	}
	remove := map[string]struct{}{
		"WAYLAND_DISPLAY": {},
		"WAYLAND_SOCKET":  {},
	}
	env := make([]string, 0, len(os.Environ())+len(replace))
	for _, value := range os.Environ() {
		key, _, _ := strings.Cut(value, "=")
		if _, drop := remove[key]; drop {
			continue
		}
		if _, overwritten := replace[key]; overwritten {
			continue
		}
		env = append(env, value)
	}
	for key, value := range replace {
		env = append(env, key+"="+value)
	}
	return env
}

func waitSimple(process *exec.Cmd) <-chan error {
	done := make(chan error, 1)
	go func() {
		done <- process.Wait()
		close(done)
	}()
	return done
}

func waitNoWait(pid int) <-chan struct{} {
	done := make(chan struct{}, 1)
	go func() {
		var siginfo [16]uint64
		for {
			_, _, errno := syscall.Syscall6(
				syscall.SYS_WAITID,
				waitidPPID,
				uintptr(pid),
				uintptr(unsafe.Pointer(&siginfo)),
				waitidWExited|waitidWNowait,
				0,
				0,
			)
			if errno != syscall.EINTR {
				break
			}
		}
		close(done)
	}()
	return done
}

func terminateGroup(pid int, exited <-chan struct{}, reap func() error) {
	select {
	case <-exited:
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = reap()
		return
	default:
	}
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	timer := time.NewTimer(750 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-exited:
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = reap()
	case <-timer.C:
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		<-exited
		_ = reap()
	}
}

func stopServer(process *exec.Cmd, done <-chan error) {
	select {
	case <-done:
		return
	default:
	}
	_ = syscall.Kill(process.Process.Pid, syscall.SIGTERM)
	timer := time.NewTimer(750 * time.Millisecond)
	defer timer.Stop()
	select {
	case <-done:
	case <-timer.C:
		_ = syscall.Kill(process.Process.Pid, syscall.SIGKILL)
		<-done
	}
}
