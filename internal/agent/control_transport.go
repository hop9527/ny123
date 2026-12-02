package agent

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/release"
	"github.com/nekopass/nekopass/internal/wsconn"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Control endpoints come in two forms:
//
//	http://host:port, https://host:port      gRPC (a direct control port)
//	ws://host[:port][/prefix], wss://...       WebSocket through the panel URL
//
// The WebSocket form needs no port of its own: it reaches the panel at
// <endpoint>/api/v1/agent/connect, through the same reverse proxy and CDN as
// the web interface.
const (
	controlPath    = "/api/v1/agent/connect"
	controlProbe   = "/api/v1/agent/probe"
	maxControlSize = 16 << 20
)

// webSocketEndpoint reports whether raw is a WebSocket control endpoint.
func webSocketEndpoint(raw string) bool {
	return strings.HasPrefix(raw, "ws://") || strings.HasPrefix(raw, "wss://")
}

// validControlEndpoint checks either endpoint form.
func validControlEndpoint(raw string) error {
	if !webSocketEndpoint(raw) {
		_, _, err := controlEndpoint(raw)
		return err
	}
	u, err := url.Parse(raw)
	bad := err != nil || u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" ||
		u.Hostname() == "" || strings.ContainsAny(raw, "\r\n\x00\\ ") || strings.HasSuffix(u.Path, "/")
	if !bad && u.Port() != "" {
		port, perr := strconv.Atoi(u.Port())
		bad = perr != nil || port < 1 || port > 65535
	}
	if bad {
		return errors.New("WebSocket control endpoint must be ws(s)://host[:port][/prefix]")
	}
	return nil
}

// controlStream is one session with the panel. Close may be called at any
// time, from any goroutine, and unblocks Recv.
type controlStream interface {
	Send(*pb.AgentMessage) error
	Recv() (*pb.ControlMessage, error)
	Close()
}

// dialControl opens a control session with endpoint, authenticated by token.
func dialControl(ctx context.Context, endpoint, token string) (controlStream, error) {
	if webSocketEndpoint(endpoint) {
		if err := validControlEndpoint(endpoint); err != nil {
			return nil, err
		}
		dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
		defer cancel()
		ws, err := wsconn.Dial(dialCtx, endpoint+controlPath, http.Header{
			"Authorization": {"Bearer " + token},
			"User-Agent":    {"nekopass-agent/" + release.Version},
		})
		if err != nil {
			return nil, err
		}
		ws.MaxPayloadBytes = maxControlSize
		w := &webSocketControl{ws: ws}
		// The session ends with the Agent.
		w.stop = context.AfterFunc(ctx, w.Close)
		return w, nil
	}
	target, transport, err := controlEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(transport), grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(maxControlSize), grpc.MaxCallSendMsgSize(maxControlSize)))
	if err != nil {
		return nil, err
	}
	streamCtx, cancel := context.WithCancel(metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token))
	stream, err := pb.NewControlClient(conn).Connect(streamCtx)
	if err != nil {
		cancel()
		conn.Close()
		return nil, err
	}
	return &grpcControl{conn: conn, stream: stream, cancel: cancel}, nil
}

type grpcControl struct {
	conn   *grpc.ClientConn
	stream pb.Control_ConnectClient
	cancel context.CancelFunc
	once   sync.Once
}

func (g *grpcControl) Send(m *pb.AgentMessage) error     { return g.stream.Send(m) }
func (g *grpcControl) Recv() (*pb.ControlMessage, error) { return g.stream.Recv() }
func (g *grpcControl) Close() {
	g.once.Do(func() {
		g.cancel()
		g.conn.Close()
	})
}

type webSocketControl struct {
	ws   *wsconn.Conn
	once sync.Once
	stop func() bool
}

func (w *webSocketControl) Send(m *pb.AgentMessage) error {
	data, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	return wsconn.SendBinary(w.ws, data)
}

// Recv returns the next configuration. A text message is the panel's
// refusal, returned as the gRPC status the same refusal carries over gRPC.
func (w *webSocketControl) Recv() (*pb.ControlMessage, error) {
	data, text, err := wsconn.Receive(w.ws)
	if err != nil {
		return nil, err
	}
	if text {
		var refusal struct {
			Code    int    `json:"code"`
			Message string `json:"message"`
		}
		if json.Unmarshal(data, &refusal) != nil || refusal.Code <= 0 || refusal.Code > int(codes.Unauthenticated) {
			return nil, errors.New("unexpected text message from the panel")
		}
		return nil, status.Error(codes.Code(refusal.Code), refusal.Message)
	}
	m := &pb.ControlMessage{}
	if err = proto.Unmarshal(data, m); err != nil {
		return nil, err
	}
	return m, nil
}

// Close ends the session at once, also while a Send waits on a stalled
// connection: the watchdog and shutdown rely on it.
func (w *webSocketControl) Close() {
	w.once.Do(func() {
		if w.stop != nil {
			w.stop()
		}
		wsconn.CloseNow(w.ws)
	})
}

// probeTimeout bounds the reachability check of an advertised endpoint.
var probeTimeout = 10 * time.Second

// probeControlEndpoint reports whether endpoint reaches a panel, without
// opening a control session: a WebSocket endpoint must answer its probe path,
// a gRPC endpoint must complete its connection handshake.
func probeControlEndpoint(ctx context.Context, endpoint string) error {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	if webSocketEndpoint(endpoint) {
		ws, err := wsconn.Dial(ctx, endpoint+controlProbe, http.Header{"User-Agent": {"nekopass-agent/" + release.Version}})
		if err != nil {
			return err
		}
		defer ws.Close()
		stop := context.AfterFunc(ctx, func() { ws.Close() })
		defer stop()
		data, text, err := wsconn.Receive(ws)
		if err != nil {
			return err
		}
		if !text || string(data) != "nekopass-control" {
			return errors.New("endpoint did not answer as a panel")
		}
		return nil
	}
	target, transport, err := controlEndpoint(endpoint)
	if err != nil {
		return err
	}
	conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(transport))
	if err != nil {
		return err
	}
	defer conn.Close()
	conn.Connect()
	for {
		state := conn.GetState()
		if state == connectivity.Ready {
			return nil
		}
		if !conn.WaitForStateChange(ctx, state) {
			if host, _, splitErr := net.SplitHostPort(target); splitErr == nil {
				return errors.New("no connection to " + host)
			}
			return ctx.Err()
		}
	}
}
