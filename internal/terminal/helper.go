package terminal

import (
	"bufio"
	"crypto/ed25519"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ErrUnsupported is returned where the helper cannot run.
var ErrUnsupported = errors.New("the web terminal helper runs only on Linux")

var (
	errKeyMissing  = errors.New("terminal public key not installed")
	errNotATicket  = errors.New("first frame is not a ticket")
	servicePattern = regexp.MustCompile(`^nekopass-agent(-[a-z0-9]{1,16})?$`)
)

// Config configures the helper.
type Config struct {
	// KeyPath is the panel's public key pinned by the installer.
	KeyPath string
	// NonceDir records used tickets.
	NonceDir string
	// MachineIDPath holds this machine's ID; tickets bound to another
	// machine are refused.
	MachineIDPath string
	// PasswdPath is where root's login shell is looked up.
	PasswdPath string
	// Shell replaces root's login shell when set (tests).
	Shell string
	// MaxDuration ends a session however active it is.
	MaxDuration time.Duration
	// TicketTimeout bounds the wait for the first frame.
	TicketTimeout time.Duration
	// Now is the clock tickets are checked against.
	Now func() time.Time

	// InputStall ends a session whose program has not taken input for this
	// long while the input queue is full; 0 means 30 s.
	InputStall time.Duration

	// start opens the shell; nil uses the PTY shell of this platform.
	start func(cfg Config, cols, rows uint16) (process, error)
}

// DefaultKeyPath is where the installer pins the panel's public key for the
// installation named service.
func DefaultKeyPath(service string) string {
	if service == "nekopass-agent" {
		return "/etc/nekopass/terminal.pub"
	}
	return "/etc/" + service + "/terminal.pub"
}

// HelperConfig returns the production configuration for the installation
// named service. keyPath "" selects DefaultKeyPath.
func HelperConfig(service, keyPath string) (Config, error) {
	if !servicePattern.MatchString(service) {
		return Config{}, errors.New("invalid service name")
	}
	if keyPath == "" {
		keyPath = DefaultKeyPath(service)
	}
	if !strings.HasPrefix(keyPath, "/") {
		return Config{}, errors.New("the terminal key path must be absolute")
	}
	return Config{
		KeyPath:       keyPath,
		NonceDir:      "/run/" + service + "-terminal-nonces",
		MachineIDPath: "/etc/machine-id",
		PasswdPath:    "/etc/passwd",
		MaxDuration:   12 * time.Hour,
		TicketTimeout: 10 * time.Second,
		Now:           time.Now,
	}, nil
}

// RunHelper serves the connection systemd passes on standard input and output
// (socket activation with Accept=yes): one terminal session.
func RunHelper(service, keyPath string) error {
	if !Supported {
		return ErrUnsupported
	}
	cfg, err := HelperConfig(service, keyPath)
	if err != nil {
		return err
	}
	conn, err := net.FileConn(os.Stdin)
	if err != nil {
		return fmt.Errorf("standard input is not a socket: %w", err)
	}
	// Standard output is the same socket; frames go through conn only, and
	// the session ends for the Agent once conn closes.
	os.Stdin.Close()
	os.Stdout.Close()
	return Serve(cfg, conn)
}

// process is a shell running on a terminal.
type process interface {
	// Read returns terminal output; it fails once the terminal is closed.
	Read([]byte) (int, error)
	// Write types into the terminal.
	Write([]byte) (int, error)
	Resize(cols, rows uint16) error
	// Wait returns when the shell exits.
	Wait() error
	// Signal sends SIGHUP, or SIGKILL when kill is set, to the shell's
	// process group.
	Signal(kill bool)
	// Close closes the terminal.
	Close() error
}

// Serve runs one session on conn. The first frame must carry a ticket that
// the pinned key signed for this machine and that was not used before; then
// the shell starts and frames are relayed until the shell exits, the
// connection closes or MaxDuration passes. A refused ticket is answered with
// an error frame and returned as an error.
func Serve(cfg Config, conn net.Conn) error {
	defer conn.Close()
	out := &frameWriter{conn: conn}
	in := bufio.NewReaderSize(conn, MaxPayload+5)
	if cfg.TicketTimeout > 0 {
		_ = conn.SetReadDeadline(time.Now().Add(cfg.TicketTimeout))
	}
	typ, payload, err := ReadFrame(in)
	if err != nil {
		return fmt.Errorf("no terminal ticket received: %w", err)
	}
	_ = conn.SetReadDeadline(time.Time{})
	if typ != FrameTicket {
		out.final(FrameError, "终端请求无效")
		return errNotATicket
	}
	claims, err := cfg.authorize(string(payload))
	if err != nil {
		out.final(FrameError, Refusal(err))
		return fmt.Errorf("terminal ticket refused: %w", err)
	}
	start := cfg.start
	if start == nil {
		start = startShell
	}
	proc, err := start(cfg, 80, 24)
	if err != nil {
		out.final(FrameError, "无法启动终端："+err.Error())
		return fmt.Errorf("start terminal shell: %w", err)
	}
	began := time.Now()
	slog.Info("terminal session started", "session_id", claims.SessionID, "server_id", claims.ServerID)
	reason := relay(cfg, proc, in, out)
	slog.Info("terminal session ended", "session_id", claims.SessionID, "server_id", claims.ServerID, "reason", reason, "duration", time.Since(began).Round(time.Second))
	return nil
}

// authorize verifies a ticket and consumes its nonce.
func (cfg Config) authorize(ticket string) (Claims, error) {
	if err := protectedFile(cfg.KeyPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return Claims{}, errKeyMissing
		}
		return Claims{}, err
	}
	data, err := os.ReadFile(cfg.KeyPath)
	if err != nil {
		return Claims{}, err
	}
	public, err := ParsePublicKey(data)
	if err != nil {
		return Claims{}, err
	}
	now := cfg.Now()
	claims, err := Verify(public, ticket, now, readMachineID(cfg.MachineIDPath))
	if err != nil {
		return claims, err
	}
	if err = (NonceStore{Dir: cfg.NonceDir}).Use(claims.Nonce, now); err != nil {
		return claims, err
	}
	return claims, nil
}

func (cfg Config) inputStall() time.Duration {
	if cfg.InputStall > 0 {
		return cfg.InputStall
	}
	return 30 * time.Second
}

// LoadPublicKey reads the panel key the installer pinned at path. The Agent
// checks terminal requests with it before connecting anything.
func LoadPublicKey(path string) (ed25519.PublicKey, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, errKeyMissing
	}
	if err != nil {
		return nil, err
	}
	return ParsePublicKey(data)
}

// Refusal is the reason shown to the administrator for a ticket that err
// refused.
func Refusal(err error) string {
	switch {
	case errors.Is(err, ErrTicketRelay):
		return "终端请求与授权不符，服务器未连接该中继地址：请重新连接"
	case errors.Is(err, ErrTicketUnbound):
		return "面板版本比节点端旧，节点端无法核对终端中转地址：请先更新面板"
	case errors.Is(err, ErrTicketInvalid):
		return "终端授权无效：服务器保存的面板公钥与当前面板不一致，请在服务器上重新运行升级命令"
	case errors.Is(err, ErrTicketExpired):
		return "终端授权已过期：请检查服务器时间是否准确，然后重新连接"
	case errors.Is(err, ErrTicketEarly):
		return "终端授权时间无效：请检查服务器时间是否准确"
	case errors.Is(err, ErrTicketMachine):
		return "终端授权不属于这台服务器（machine-id 不一致）"
	case errors.Is(err, ErrTicketUsed):
		return "终端授权已使用，请重新连接"
	case errors.Is(err, errKeyMissing):
		return "未启用终端：请在服务器上重新运行升级命令"
	}
	return "终端服务无法验证授权：" + err.Error()
}

// relay copies frames between the Agent and the shell and returns why the
// session ended.
func relay(cfg Config, proc process, in *bufio.Reader, out *frameWriter) string {
	defer proc.Close()
	outputDone := make(chan struct{})
	go func() {
		defer close(outputDone)
		buf := make([]byte, 32<<10)
		for {
			n, err := proc.Read(buf)
			if n > 0 && out.write(FrameOutput, buf[:n]) != nil {
				return
			}
			if err != nil {
				return
			}
		}
	}()
	// Input is queued so the end of the connection is seen even while a
	// program does not read its terminal. When the queue stays full, the
	// session ends rather than stop reading the connection: an
	// administrator who left must not leave a root shell behind.
	inputs := make(chan []byte, 64)
	stop := make(chan struct{})
	defer close(stop)
	closed := make(chan struct{})
	go func() {
		defer close(inputs)
		defer close(closed)
		for {
			typ, payload, err := ReadFrame(in)
			if err != nil {
				return
			}
			switch typ {
			case FrameInput:
				select {
				case inputs <- payload:
					continue
				case <-stop:
					return
				default:
				}
				stalled := time.NewTimer(cfg.inputStall())
				select {
				case inputs <- payload:
					stalled.Stop()
				case <-stop:
					stalled.Stop()
					return
				case <-stalled.C:
					out.final(FrameError, "终端程序长时间未读取输入，会话已结束")
					return
				}
			case FrameResize:
				if cols, rows, ok := ParseResize(payload); ok {
					_ = proc.Resize(cols, rows)
				}
			}
		}
	}()
	go func() {
		for payload := range inputs {
			// After the shell is gone writes fail; the rest is dropped.
			_, _ = proc.Write(payload)
		}
	}()
	exited := make(chan error, 1)
	go func() { exited <- proc.Wait() }()
	limit := time.NewTimer(cfg.MaxDuration)
	defer limit.Stop()
	select {
	case err := <-exited:
		// Let the shell's last output through before saying it ended.
		select {
		case <-outputDone:
		case <-time.After(time.Second):
		}
		out.final(FrameExit, exitMessage(err))
		proc.Signal(false)
		return "shell exited"
	case <-closed:
		hangUp(proc, exited)
		return "connection closed"
	case <-limit.C:
		out.final(FrameError, fmt.Sprintf("终端会话已达 %d 小时上限", int(cfg.MaxDuration.Hours())))
		hangUp(proc, exited)
		return "time limit"
	}
}

// hangUp ends the shell like a closed terminal: SIGHUP to its process group,
// SIGKILL if it is still running two seconds later.
func hangUp(proc process, exited <-chan error) {
	proc.Signal(false)
	select {
	case <-exited:
		return
	case <-time.After(2 * time.Second):
	}
	proc.Signal(true)
	select {
	case <-exited:
	case <-time.After(2 * time.Second):
	}
}

func exitMessage(err error) string {
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if code := exit.ExitCode(); code >= 0 {
			return fmt.Sprintf("会话已结束（退出码 %d）", code)
		}
		return "会话已被终止"
	}
	return "会话已结束"
}

// frameWriter serializes frames to the Agent.
type frameWriter struct {
	mu     sync.Mutex
	conn   net.Conn
	failed bool
}

func (w *frameWriter) write(typ byte, payload []byte) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failed {
		return net.ErrClosed
	}
	err := WriteFrame(w.conn, typ, payload)
	if err != nil {
		w.failed = true
	}
	return err
}

// final sends a last message without waiting on an Agent that stopped
// reading.
func (w *frameWriter) final(typ byte, text string) {
	_ = w.conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	_ = w.write(typ, []byte(text))
}

// readMachineID returns this machine's ID, or "" when it cannot be read.
func readMachineID(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	id := strings.ToLower(strings.TrimSpace(string(data)))
	if !hex32.MatchString(id) {
		return ""
	}
	return id
}

// shellEnvironment is the whole environment of the shell: nothing of the
// helper's environment reaches it.
func shellEnvironment(shell string) []string {
	return []string{
		"TERM=xterm-256color",
		"HOME=/root",
		"USER=root",
		"LOGNAME=root",
		"SHELL=" + shell,
		"PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		"LANG=C.UTF-8",
		// The installer stops the Agent, which carries this session, and
		// would be killed with it; it refuses to run here.
		"NEKOPASS_WEB_TERMINAL=1",
	}
}

// rootShellField returns root's login shell from passwd data, or "".
func rootShellField(passwd []byte) string {
	for _, line := range strings.Split(string(passwd), "\n") {
		fields := strings.Split(strings.TrimRight(line, "\r"), ":")
		if len(fields) == 7 && fields[0] == "root" {
			return fields[6]
		}
	}
	return ""
}

// loginShell is root's login shell if it can run commands, else /bin/bash,
// else /bin/sh.
func loginShell(passwdPath string) string {
	candidates := []string{"/bin/bash", "/bin/sh"}
	if data, err := os.ReadFile(passwdPath); err == nil {
		if shell := rootShellField(data); shell != "" {
			candidates = append([]string{shell}, candidates...)
		}
	}
	for _, shell := range candidates {
		if usableShell(shell) {
			return shell
		}
	}
	return "/bin/sh"
}

func usableShell(path string) bool {
	if !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\x00\r\n") {
		return false
	}
	if base := filepath.Base(path); base == "nologin" || base == "false" {
		return false
	}
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0
}
