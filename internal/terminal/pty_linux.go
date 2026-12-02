//go:build linux

package terminal

import (
	"os"
	"os/exec"
	"strconv"
	"syscall"

	"golang.org/x/sys/unix"
)

// Supported reports whether the helper can run on this system.
const Supported = true

// startShell starts root's login shell on a new pseudo-terminal, in a new
// session whose controlling terminal it is, with a clean environment.
func startShell(cfg Config, cols, rows uint16) (process, error) {
	shell := cfg.Shell
	if shell == "" {
		shell = loginShell(cfg.PasswdPath)
	}
	master, slave, err := openPTY()
	if err != nil {
		return nil, err
	}
	// The child holds its own copies; the helper keeps only the master.
	defer slave.Close()
	p := &ptyShell{master: master}
	if err = p.Resize(cols, rows); err != nil {
		master.Close()
		return nil, err
	}
	dir := "/root"
	if unix.Access(dir, unix.X_OK) != nil {
		dir = "/"
	}
	cmd := exec.Command(shell, "-l")
	cmd.Dir = dir
	cmd.Env = shellEnvironment(shell)
	// os/exec hands *os.File values to the child in blocking mode.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = slave, slave, slave
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Setctty: true, Ctty: 0}
	if err = cmd.Start(); err != nil {
		master.Close()
		return nil, err
	}
	p.cmd = cmd
	return p, nil
}

// openPTY opens a pseudo-terminal pair. The master stays non-blocking, so
// closing it interrupts a pending read.
func openPTY() (master, slave *os.File, err error) {
	master, err = os.OpenFile("/dev/ptmx", os.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, nil, err
	}
	var number uint32
	err = control(master, func(fd int) error {
		if err := unix.IoctlSetPointerInt(fd, unix.TIOCSPTLCK, 0); err != nil {
			return err
		}
		n, err := unix.IoctlGetUint32(fd, unix.TIOCGPTN)
		number = n
		return err
	})
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	slave, err = os.OpenFile("/dev/pts/"+strconv.FormatUint(uint64(number), 10), os.O_RDWR|unix.O_NOCTTY|unix.O_CLOEXEC, 0)
	if err != nil {
		master.Close()
		return nil, nil, err
	}
	return master, slave, nil
}

// control runs fn with f's descriptor without switching f to blocking mode,
// which (*os.File).Fd would do.
func control(f *os.File, fn func(fd int) error) error {
	raw, err := f.SyscallConn()
	if err != nil {
		return err
	}
	var inner error
	if err = raw.Control(func(fd uintptr) { inner = fn(int(fd)) }); err != nil {
		return err
	}
	return inner
}

type ptyShell struct {
	master *os.File
	cmd    *exec.Cmd
}

func (p *ptyShell) Read(b []byte) (int, error)  { return p.master.Read(b) }
func (p *ptyShell) Write(b []byte) (int, error) { return p.master.Write(b) }
func (p *ptyShell) Close() error                { return p.master.Close() }
func (p *ptyShell) Wait() error                 { return p.cmd.Wait() }

func (p *ptyShell) Resize(cols, rows uint16) error {
	return control(p.master, func(fd int) error {
		return unix.IoctlSetWinsize(fd, unix.TIOCSWINSZ, &unix.Winsize{Col: cols, Row: rows})
	})
}

func (p *ptyShell) Signal(kill bool) {
	signal := unix.SIGHUP
	if kill {
		signal = unix.SIGKILL
	}
	// The shell leads its own session, so its PID is its process group.
	_ = unix.Kill(-p.cmd.Process.Pid, signal)
}
