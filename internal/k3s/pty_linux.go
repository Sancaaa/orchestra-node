//go:build linux

package k3s

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"time"
	"unsafe"
)

// Linux PTY ioctl constants from <uapi/asm-generic/ioctls.h> (shared across x86_64/arm64/arm).
const (
	ioctlTIOCGPTN   = 0x80045430
	ioctlTIOCSPTLCK = 0x40045431
)

// PodShell is an interactive `kubectl exec -it` process attached to a PTY.
type PodShell struct {
	ptmx   *os.File
	cmd    *exec.Cmd
	exited chan struct{}
	Cmd    string
}

func ClampTermSize(cols, rows int) (int, int) {
	if cols < 20 {
		cols = 80
	} else if cols > 400 {
		cols = 400
	}
	if rows < 5 {
		rows = 24
	} else if rows > 200 {
		rows = 200
	}
	return cols, rows
}

func openPTY() (ptmx, pts *os.File, err error) {
	ptmx, err = os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	defer func() {
		if err != nil {
			_ = ptmx.Close()
		}
	}()

	var unlock int32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), ioctlTIOCSPTLCK, uintptr(unsafe.Pointer(&unlock))); errno != 0 {
		return nil, nil, fmt.Errorf("unlock pty: %w", errno)
	}
	var ptyNum uint32
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, ptmx.Fd(), ioctlTIOCGPTN, uintptr(unsafe.Pointer(&ptyNum))); errno != 0 {
		return nil, nil, fmt.Errorf("get pty number: %w", errno)
	}

	ptsPath := "/dev/pts/" + strconv.FormatUint(uint64(ptyNum), 10)
	pts, err = os.OpenFile(ptsPath, os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open %s: %w", ptsPath, err)
	}
	return ptmx, pts, nil
}

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func setWinsize(f *os.File, cols, rows int) error {
	ws := winsize{Row: uint16(rows), Col: uint16(cols)}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCSWINSZ, uintptr(unsafe.Pointer(&ws)))
	if errno != 0 {
		return errno
	}
	return nil
}

// StartPodShell launches `kubectl exec -it <name> -n <namespace> [-c <container>] -- sh`
// inside a fresh PTY so interactive programs work cleanly from xterm.js.
func (m *Manager) StartPodShell(ctx context.Context, namespace, name, container string, cols, rows int) (*PodShell, error) {
	if !ValidName(namespace) || !ValidName(name) {
		return nil, errInvalidName
	}
	if container != "" && !ValidName(container) {
		return nil, errInvalidName
	}
	if err := m.checkKubeconfig(); err != nil {
		return nil, err
	}

	args := []string{"exec", "-it", name, "-n", namespace}
	if container != "" {
		args = append(args, "-c", container)
	}
	args = append(args, "--", "sh")

	ptmx, pts, err := openPTY()
	if err != nil {
		return nil, err
	}
	cols, rows = ClampTermSize(cols, rows)
	_ = setWinsize(ptmx, cols, rows)

	cmd := m.kubectlCommand(ctx, args...)
	cmd.Env = append(cmd.Env, "TERM=xterm-256color")
	cmd.Stdin = pts
	cmd.Stdout = pts
	cmd.Stderr = pts
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}

	if err := cmd.Start(); err != nil {
		_ = pts.Close()
		_ = ptmx.Close()
		if errors.Is(err, exec.ErrNotFound) {
			return nil, errors.New("kubectl was not found: install k3s first")
		}
		return nil, err
	}
	_ = pts.Close()

	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exited)
	}()

	return &PodShell{
		ptmx:   ptmx,
		cmd:    cmd,
		exited: exited,
		Cmd:    kubectlLine(args),
	}, nil
}

func (s *PodShell) Read(p []byte) (int, error)  { return s.ptmx.Read(p) }
func (s *PodShell) Write(p []byte) (int, error) { return s.ptmx.Write(p) }

func (s *PodShell) Resize(cols, rows int) error {
	c, r := ClampTermSize(cols, rows)
	return setWinsize(s.ptmx, c, r)
}

func (s *PodShell) Close() {
	_ = s.ptmx.Close()
	select {
	case <-s.exited:
		return
	case <-time.After(300 * time.Millisecond):
	}
	if s.cmd.Process != nil {
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGHUP)
		select {
		case <-s.exited:
			return
		case <-time.After(1 * time.Second):
		}
		_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
		<-s.exited
	}
}
