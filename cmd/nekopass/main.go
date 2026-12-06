package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"runtime"
	"runtime/debug"
	"syscall"
	"time"

	"github.com/nekopass/nekopass/internal/control"
	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/nekopass/nekopass/internal/store"
	"github.com/nekopass/nekopass/internal/udpot/bridgecmd"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/keepalive"
	"google.golang.org/grpc/status"
)

func main() {
	if err := run(); err != nil {
		slog.Error("control stopped", "error", err)
		os.Exit(1)
	}
}
func run() error {
	mode := flag.String("mode", "serve", "serve, migrate, bootstrap, reset-admin, init-settings, check-update, queue-node-updates, udpot-bridge")
	adminName := flag.String("admin-name", "", "administrator username for local CLI commands")
	randomPassword := flag.Bool("random-password", false, "generate the initial administrator password")
	httpAddr := flag.String("http", ":8080", "HTTP listen address (TLS terminates at your reverse proxy)")
	grpcAddr := flag.String("grpc", ":9443", "agent control listen address")
	web := flag.String("web", "/opt/nekopass/web", "built frontend directory")
	showVersion := flag.Bool("version", false, "show build version")
	// A separate flag keeps the -version line, which deployment scripts parse
	// by exact text, unchanged.
	showProtocol := flag.Bool("protocol", false, "show the configuration capability version")
	udpotListen := flag.String("udpot-listen", "0.0.0.0:8443", "udpot-bridge: TCP listen address of the UDP over TCP bridge")
	udpotToken := flag.String("udpot-token", os.Getenv("NEKOPASS_UDPOT_TOKEN"), "udpot-bridge: shared token the exit proves (or NEKOPASS_UDPOT_TOKEN)")
	udpotAllow := flag.String("udpot-allow", "", "udpot-bridge: comma separated target CIDRs; empty allows every target")
	udpotSessions := flag.Int("udpot-max-sessions", 4096, "udpot-bridge: concurrent session limit")
	udpotIdle := flag.Int("udpot-idle", 120, "udpot-bridge: seconds a silent session is kept open")
	udpotCert := flag.String("udpot-tls-cert", "", "udpot-bridge: certificate file to terminate TLS")
	udpotKey := flag.String("udpot-tls-key", "", "udpot-bridge: private key file for that certificate")
	flag.Parse()
	if *showProtocol {
		fmt.Println(pb.CurrentVersion)
		return nil
	}
	if *showVersion {
		fmt.Printf("nekopass %s %s/%s\n", release.Version, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if *mode == "udpot-bridge" {
		return bridgecmd.Run(ctx, bridgecmd.Options{Listen: *udpotListen, Token: *udpotToken, Allow: []string{*udpotAllow}, MaxSessions: *udpotSessions, IdleSeconds: *udpotIdle, TLSCert: *udpotCert, TLSKey: *udpotKey})
	}
	if *mode == "check-update" {
		latest, err := release.NewClient().Latest(ctx)
		if err != nil {
			return err
		}
		return json.NewEncoder(os.Stdout).Encode(map[string]any{
			"current_version": release.Version, "latest": latest, "update_available": release.Newer(latest.Version, release.Version),
		})
	}
	// Only the long-running panel bounds a single statement. The one-shot modes
	// (migrate, bootstrap, reset-admin) must be allowed to finish a large
	// ALTER TABLE instead of failing halfway through.
	options := store.Options{}
	if *mode == "serve" {
		options.StatementTimeout = store.ServeStatementTimeout()
	}
	p, err := store.OpenWithOptions(ctx, os.Getenv("NEKOPASS_DATABASE_URL"), options)
	if err != nil {
		return err
	}
	defer p.Close()
	if *mode == "migrate" {
		return store.Migrate(ctx, p)
	}
	if *mode == "queue-node-updates" {
		count, err := control.QueueNodeUpdates(ctx, p)
		if err == nil {
			fmt.Printf("已为 %d 个节点安排更新。\n", count)
		}
		return err
	}
	if *mode == "bootstrap" {
		username := *adminName
		if username == "" {
			username = os.Getenv("NEKOPASS_ADMIN_USERNAME")
		}
		if *randomPassword {
			if username == "" {
				username = "admin"
			}
			password, generateErr := control.RandomAdministratorPassword()
			if generateErr != nil {
				return generateErr
			}
			if err = control.Bootstrap(ctx, p, username, password); err != nil {
				return err
			}
			fmt.Printf("管理员账号：%s\n管理员密码：%s\n", username, password)
			return nil
		}
		return control.Bootstrap(ctx, p, username, os.Getenv("NEKOPASS_ADMIN_PASSWORD"))
	}
	if *mode == "reset-admin" {
		username, password, resetErr := control.ResetAdministratorPassword(ctx, p, *adminName)
		if resetErr != nil {
			return resetErr
		}
		fmt.Printf("管理员账号：%s\n新的管理员密码：%s\n旧登录会话已失效。\n", username, password)
		return nil
	}
	if *mode == "init-settings" {
		var settings control.InstallationSettings
		decoder := json.NewDecoder(io.LimitReader(os.Stdin, 16384))
		decoder.DisallowUnknownFields()
		if err = decoder.Decode(&settings); err != nil {
			return errors.New("invalid installation settings")
		}
		if decoder.Decode(new(any)) != io.EOF {
			return errors.New("invalid installation settings")
		}
		return control.InitializeInstallationSettings(ctx, p, settings)
	}
	if *mode != "serve" {
		return errors.New("invalid mode")
	}
	if err = store.CheckSchema(ctx, p); err != nil {
		return err
	}
	server := control.NewWithContext(ctx, p)
	updateDir := os.Getenv("NEKOPASS_PANEL_UPDATE_DIR")
	if updateDir == "" {
		updateDir = "/var/lib/nekopass"
	}
	server.SetPanelUpdateDirectory(updateDir)
	go supervise(ctx, "subscription clock", server.RunSubscriptionClock)
	go supervise(ctx, "certificate clock", server.RunCertificateClock)
	go supervise(ctx, "telegram bot", server.RunTelegramBot)
	go supervise(ctx, "panel probe", server.RunPanelProbe)
	go supervise(ctx, "rule traffic maintenance", server.RunRuleTrafficMaintenance)
	if trusted, exists := os.LookupEnv("NEKOPASS_TRUSTED_PROXIES"); exists {
		if err = server.SetTrustedProxies(trusted); err != nil {
			return err
		}
	}
	httpServer := &http.Server{Addr: *httpAddr, Handler: server.Handler(control.WebFiles(os.DirFS(*web))), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 30 * time.Second, IdleTimeout: 60 * time.Second}
	grpcOptions := controlServerOptions()
	// Legacy certificate variables apply only to the separate Agent listener.
	// New installations may terminate gRPC TLS at Nginx as well.
	certFile, keyFile := os.Getenv("NEKOPASS_GRPC_TLS_CERT"), os.Getenv("NEKOPASS_GRPC_TLS_KEY")
	if certFile == "" && keyFile == "" {
		certFile, keyFile = os.Getenv("NEKOPASS_TLS_CERT"), os.Getenv("NEKOPASS_TLS_KEY")
	}
	ln, agentCredentials, err := server.StartAgentListener(ctx, *grpcAddr, certFile, keyFile)
	if err != nil {
		return err
	}
	defer ln.Close()
	grpcOptions = append(grpcOptions, grpc.Creds(agentCredentials))
	grpcServer := grpc.NewServer(grpcOptions...)
	pb.RegisterControlServer(grpcServer, server.Stream())
	errCh := make(chan error, 2)
	go func() { errCh <- grpcServer.Serve(ln) }()
	go func() { errCh <- httpServer.ListenAndServe() }()
	slog.Info("control ready", "http", *httpAddr, "grpc", ln.Addr().String())
	select {
	case <-ctx.Done():
	case err = <-errCh:
	}
	grpcServer.Stop()
	shutdown, c := context.WithTimeout(context.Background(), 10*time.Second)
	defer c()
	_ = httpServer.Shutdown(shutdown)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return err
}

func controlServerOptions() []grpc.ServerOption {
	return []grpc.ServerOption{
		grpc.MaxRecvMsgSize(control.MaxControlMessageBytes),
		grpc.MaxSendMsgSize(control.MaxControlMessageBytes),
		// A node keeps its advisory lock until its stream ends, so after a silent
		// disconnect (a new node IP, say) its agent is refused "node already
		// connected" until keepalive drops the dead connection. Agents report
		// every second, so these pings only go to a connection already silent.
		// Agents set no client keepalive, so the default enforcement policy
		// never rejects them.
		grpc.KeepaliveParams(keepalive.ServerParameters{Time: 10 * time.Second, Timeout: 5 * time.Second}),
		// grpc-go does not recover handler panics; one would end the process
		// and drop every node stream.
		grpc.ChainUnaryInterceptor(recoverUnary),
		grpc.ChainStreamInterceptor(recoverStream),
	}
}

func recoverUnary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = handlerPanic(info.FullMethod, r)
		}
	}()
	return handler(ctx, req)
}

func recoverStream(srv any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = handlerPanic(info.FullMethod, r)
		}
	}()
	return handler(srv, stream)
}

// handlerPanic runs in the deferred recover, before the stack unwinds, so the
// logged stack still shows where the panic happened.
func handlerPanic(method string, r any) error {
	slog.Error("gRPC handler panicked", "method", method, "panic", r, "stack", string(debug.Stack()))
	return status.Error(codes.Internal, "internal error")
}

var loopRestartDelay = 10 * time.Second

// supervise runs a background loop until it returns or ctx ends. A panic is
// logged with its stack and the loop restarts after loopRestartDelay, so one
// bad iteration neither stops the panel nor silently ends that duty.
func supervise(ctx context.Context, name string, loop func(context.Context)) {
	for runRecovered(ctx, name, loop) {
		select {
		case <-ctx.Done():
			return
		case <-time.After(loopRestartDelay):
		}
	}
}

// runRecovered reports whether loop panicked.
func runRecovered(ctx context.Context, name string, loop func(context.Context)) (panicked bool) {
	defer func() {
		if r := recover(); r != nil {
			slog.Error("background loop panicked; restarting", "loop", name, "panic", r, "stack", string(debug.Stack()), "restart_in", loopRestartDelay)
			panicked = true
		}
	}()
	loop(ctx)
	return false
}
