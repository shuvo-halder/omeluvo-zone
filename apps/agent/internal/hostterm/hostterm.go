// Package hostterm runs a login shell on the host attached to a real
// PTY (full VPS console). Stdlib only: /dev/ptmx + ioctls, no x/sys.
//
// Security: this is a root shell when the agent runs as root. The panel
// gates it behind the per-node host-tools opt-in, owner/admin role and
// audit logging; the agent only ever starts a session on panel command.
package hostterm

import (
	"fmt"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

// Linux ioctl numbers (asm-generic; valid on amd64/arm64).
const (
	tiocgptn   = 0x80045430 // get PTY number
	tiocsptlck = 0x40045431 // lock/unlock PTY
	tiocswinsz = 0x5414     // set window size
)

type winsize struct {
	rows, cols, xpix, ypix uint16
}

func ioctl(fd uintptr, req uint, arg unsafe.Pointer) error {
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, fd, uintptr(req), uintptr(arg))
	if errno != 0 {
		return errno
	}
	return nil
}

// openPTY allocates a PTY pair. Caller owns master; slave is handed to
// the child process.
func openPTY(cols, rows int) (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open /dev/ptmx: %w", err)
	}
	defer func() {
		if err != nil {
			master.Close()
		}
	}()
	var ptn uint
	if err = ioctl(master.Fd(), tiocgptn, unsafe.Pointer(&ptn)); err != nil {
		return nil, nil, fmt.Errorf("TIOCGPTN: %w", err)
	}
	unlock := 0
	if err = ioctl(master.Fd(), tiocsptlck, unsafe.Pointer(&unlock)); err != nil {
		return nil, nil, fmt.Errorf("TIOCSPTLCK: %w", err)
	}
	slave, err = os.OpenFile(fmt.Sprintf("/dev/pts/%d", ptn), os.O_RDWR|syscall.O_NOCTTY, 0)
	if err != nil {
		return nil, nil, fmt.Errorf("open pts slave: %w", err)
	}
	if cols > 0 && rows > 0 {
		_ = Resize(master, cols, rows)
	}
	return master, slave, nil
}

// Resize sets the PTY window size (delivers SIGWINCH to the shell).
func Resize(master *os.File, cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > 1000 || rows > 1000 {
		return fmt.Errorf("invalid size %dx%d", cols, rows)
	}
	ws := winsize{rows: uint16(rows), cols: uint16(cols)}
	return ioctl(master.Fd(), tiocswinsz, unsafe.Pointer(&ws))
}

// Session is one host shell on a PTY.
type Session struct {
	Master *os.File
	cmd    *exec.Cmd
	once   sync.Once
}

// ShellPath picks the login shell: bash preferred, sh fallback.
func ShellPath() string {
	if _, err := os.Stat("/bin/bash"); err == nil {
		return "/bin/bash"
	}
	return "/bin/sh"
}

// Start spawns a login shell on a fresh PTY as session leader with the
// PTY as controlling terminal, so job control, top, vim etc. work.
func Start(cols, rows int) (*Session, error) {
	master, slave, err := openPTY(cols, rows)
	if err != nil {
		return nil, err
	}
	home, _ := os.UserHomeDir()
	if home == "" {
		home = "/"
	}
	cmd := exec.Command(ShellPath(), "-l")
	cmd.Stdin = slave
	cmd.Stdout = slave
	cmd.Stderr = slave
	cmd.Dir = home
	cmd.Env = append(os.Environ(),
		"TERM=xterm-256color",
		"HOME="+home,
		"SHELL="+ShellPath(),
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err := cmd.Start(); err != nil {
		master.Close()
		slave.Close()
		return nil, fmt.Errorf("start shell: %w", err)
	}
	slave.Close() // child holds its own copy
	return &Session{Master: master, cmd: cmd}, nil
}

// Wait blocks until the shell exits and reaps it.
func (s *Session) Wait() error { return s.cmd.Wait() }

// Close hangs up the PTY and kills the shell's process group.
func (s *Session) Close() {
	s.once.Do(func() {
		if s.cmd.Process != nil {
			// Negative PID: whole process group (shell is leader).
			_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGHUP)
		}
		_ = s.Master.Close()
		// Give the shell a moment to exit on SIGHUP, then force it.
		done := make(chan struct{})
		go func() { _ = s.cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			if s.cmd.Process != nil {
				_ = syscall.Kill(-s.cmd.Process.Pid, syscall.SIGKILL)
			}
			<-done
		}
	})
}
