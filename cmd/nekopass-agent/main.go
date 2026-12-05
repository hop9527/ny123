package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"syscall"

	"github.com/nekopass/nekopass/internal/agent"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/nekopass/nekopass/internal/terminal"
	"github.com/nekopass/nekopass/internal/udpot/bridgecmd"
)

var version = "dev"

func main() {
	if err := run(); err != nil {
		slog.Error("agent stopped", "error", err)
		os.Exit(1)
	}
}
func run() error {
	server := flag.String("server", os.Getenv("NEKOPASS_SERVER"), "control endpoint: wss://panel-host (through the panel URL), https://host:port (verified TLS) or http://host:port (h2c)")
	statePath := flag.String("state", "/var/lib/nekopass-agent/state.db", "durable state; never delete or clone between nodes")
	showVersion := flag.Bool("version", false, "show build version")
	// A separate flag keeps the -version line, which the updater parses by
	// exact text, unchanged.
	showProtocol := flag.Bool("protocol", false, "show the configuration capability version")
	terminalHelper := flag.Bool("terminal-helper", false, "serve one web terminal session on the socket in stdin/stdout (root helper started by <service>-terminal.socket)")
	terminalKey := flag.String("terminal-key", "", "panel public key for terminal tickets (default /etc/nekopass/terminal.pub, or /etc/<service>/terminal.pub)")
	serviceName := flag.String("service", "nekopass-agent", "service name of this installation, used by -terminal-helper")
	mode := flag.String("mode", "serve", "serve or udpot-bridge")
	debugListen := flag.String("debug-listen", "", "serve pprof on this address, e.g. 127.0.0.1:6060; empty disables it")
	udpotListen := flag.String("udpot-listen", "0.0.0.0:8443", "udpot-bridge: TCP listen address of the UDP over TCP bridge")
	udpotToken := flag.String("udpot-token", os.Getenv("NEKOPASS_UDPOT_TOKEN"), "udpot-bridge: shared token the exit proves (or NEKOPASS_UDPOT_TOKEN)")
	udpotAllow := flag.String("udpot-allow", "", "udpot-bridge: comma separated target CIDRs; empty allows every target")
	udpotSessions := flag.Int("udpot-max-sessions", 4096, "udpot-bridge: concurrent session limit")
	udpotIdle := flag.Int("udpot-idle", 120, "udpot-bridge: seconds a silent session is kept open")
	udpotCert := flag.String("udpot-tls-cert", "", "udpot-bridge: certificate file to terminate TLS")
	udpotKey := flag.String("udpot-tls-key", "", "udpot-bridge: private key file for that certificate")
	flag.Parse()
	if version != "dev" {
		release.Version = version
	}
	if *showProtocol {
		fmt.Println(pb.CurrentVersion)
		return nil
	}
	if *showVersion {
		fmt.Printf("nekopass-agent %s %s/%s\n", release.Version, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if *terminalHelper {
		if err := terminal.RunHelper(*serviceName, *terminalKey); err != nil {
			slog.Warn("terminal session not served", "error", err)
			os.Exit(1)
		}
		return nil
	}
	if *mode == "udpot-bridge" {
		ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer cancel()
		return bridgecmd.Run(ctx, bridgecmd.Options{Listen: *udpotListen, Token: *udpotToken, Allow: []string{*udpotAllow}, MaxSessions: *udpotSessions, IdleSeconds: *udpotIdle, TLSCert: *udpotCert, TLSKey: *udpotKey})
	}
	if *mode != "serve" {
		return errors.New("invalid mode")
	}
	if err := os.MkdirAll(filepath.Dir(*statePath), 0700); err != nil {
		return err
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if *debugListen != "" {
		if err := startDebugServer(ctx, *debugListen); err != nil {
			return err
		}
	}
	for restarts := 0; ; restarts++ {
		err := runAgent(ctx, *server, *statePath)
		// After joining a new server the state is archived when it is opened
		// again. That happens here, in this process: the service stays up,
		// and nothing that restarts it can bring back an older build that
		// would not archive it.
		if !errors.Is(err, agent.ErrStateReset) || ctx.Err() != nil || restarts >= 3 {
			return err
		}
		slog.Info("restarting the Agent with the previous server's accounting archived")
	}
}

// runAgent opens the state and runs the Agent until ctx ends or Run returns.
func runAgent(ctx context.Context, server, statePath string) error {
	state, err := agent.OpenState(statePath)
	if err != nil {
		return err
	}
	defer state.Close()
	engine, err := agent.NewEngine(state, 0)
	if err != nil {
		return err
	}
	defer engine.Close()
	// The privileged updater is installed separately; Agent retains its normal user.
	service := filepath.Base(filepath.Dir(statePath))
	configDir := "/etc/" + service
	if service == "nekopass-agent" {
		configDir = "/etc/nekopass"
	}
	_, sourceErr := os.Stat(filepath.Join(configDir, "ny123-agent-source"))
	if _, err := os.Stat("/etc/systemd/system/" + service + "-update.path"); err == nil && (!release.ValidCommit(release.Version) || sourceErr == nil) {
		if err = engine.SetUpdateDirectory(filepath.Dir(statePath)); err != nil {
			return err
		}
	}
	// The installer's --connect-host and the root terminal helper's socket
	// and pinned panel key.
	engine.SetIdentity(os.Getenv("NEKOPASS_CONNECT_HOST"), "/run/"+service+"-terminal.sock", terminal.DefaultKeyPath(service))
	// What Run starts ends with it, before the engine closes.
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	slog.Info("agent starting", "server", server)
	return agent.Run(runCtx, engine, server, os.Getenv("NEKOPASS_NODE_TOKEN"))
}
