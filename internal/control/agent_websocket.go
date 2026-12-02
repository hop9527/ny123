package control

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	pb "github.com/nekopass/nekopass/internal/protocol"
	"github.com/nekopass/nekopass/internal/wsconn"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Stream returns the server's control stream service. gRPC and WebSocket
// connections must share it: it tracks which nodes are connected.
func (s *Server) Stream() *StreamServer {
	s.streamOnce.Do(func() { s.stream = &StreamServer{Server: s} })
	return s.stream
}

// agentWebSocket serves the control stream at the panel URL, so Agents need
// no separate control port. Each binary message carries one protobuf
// message; a refusal is a final text message {"code":N,"message":"..."}.
func (s *StreamServer) agentWebSocket(w http.ResponseWriter, r *http.Request) {
	token, _ := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	peerIP := s.Server.webSocketPeerIP(r)
	wsconn.Accept(w, r, wsconn.AcceptOptions{MaxMessage: MaxControlMessageBytes}, func(ws *wsconn.Conn) {
		ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
		defer cancel()
		var err error
		if token == "" {
			err = status.Error(codes.Unauthenticated, "node token required")
		} else {
			err = s.serve(ctx, &webSocketTransport{ws: ws, cancel: cancel}, token, peerIP)
		}
		if st, ok := status.FromError(err); ok && err != nil {
			data, _ := json.Marshal(map[string]any{"code": int(st.Code()), "message": st.Message()})
			_ = ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
			_ = wsconn.SendText(ws, string(data))
		}
	})
}

// controlSendTimeout bounds one configuration sent over a WebSocket. An
// Agent that stopped reading would otherwise keep the stream, and with it
// the node, until TCP gives up: the node's new connections are refused
// while it lasts. It allows a 16 MiB configuration at about 300 KB/s.
const controlSendTimeout = time.Minute

// agentProbe lets an Agent check that this panel URL reaches the panel
// before it moves its control connection here.
func agentProbe(w http.ResponseWriter, r *http.Request) {
	wsconn.Accept(w, r, wsconn.AcceptOptions{MaxMessage: 64}, func(ws *wsconn.Conn) {
		_ = wsconn.SendText(ws, "nekopass-control")
	})
}

type webSocketTransport struct {
	ws     *wsconn.Conn
	cancel context.CancelFunc
}

func (t *webSocketTransport) Recv() (*pb.AgentMessage, error) {
	data, text, err := wsconn.Receive(t.ws)
	if err != nil {
		// A closed connection ends the stream; nothing waits for the
		// request context of a hijacked connection.
		t.cancel()
		return nil, err
	}
	if text {
		return nil, status.Error(codes.InvalidArgument, "binary protobuf messages expected")
	}
	report := &pb.AgentMessage{}
	if err = proto.Unmarshal(data, report); err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid report encoding")
	}
	return report, nil
}

func (t *webSocketTransport) Send(m *pb.ControlMessage) error {
	data, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	_ = t.ws.SetWriteDeadline(time.Now().Add(controlSendTimeout))
	return wsconn.SendBinary(t.ws, data)
}

// webSocketPeerIP is the Agent address of a request that reached the panel
// through its reverse proxies, when it can be told.
func (s *Server) webSocketPeerIP(r *http.Request) string {
	ip := net.ParseIP(s.clientIP(r))
	if ip == nil || s.trustedProxy(ip) {
		return ""
	}
	return observedStatusIP(ip.String())
}

// advertisedEndpoint is the control endpoint the panel asks an Agent to use:
// the configured direct endpoint, else the panel URL for Agents that can
// connect through it.
func (s *Server) advertisedEndpoint(protocol int32) string {
	if s.agentListener == nil {
		return ""
	}
	plan := s.agentListener.current()
	if plan.endpoint != "" {
		return plan.endpoint
	}
	// Only an encrypted panel URL is offered: a plain-HTTP panel URL (a test
	// panel) could move an Agent off TLS.
	if protocol >= pb.PanelTransportVersion && strings.HasPrefix(plan.panelEndpoint, "wss://") {
		return plan.panelEndpoint
	}
	return ""
}

// panelControlEndpoint turns the panel URL into the Agent's WebSocket
// control endpoint: https://host[:port][/prefix] -> wss://host[:port][/prefix].
func panelControlEndpoint(panelURL string) string {
	u, err := url.Parse(strings.TrimRight(panelURL, "/"))
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || !ValidTarget(strings.Trim(u.Hostname(), "[]")) {
		return ""
	}
	switch u.Scheme {
	case "https":
		u.Scheme = "wss"
	case "http":
		u.Scheme = "ws"
	default:
		return ""
	}
	return u.String()
}

var machineIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func reportedMachineID(v string) string {
	v = strings.ToLower(strings.TrimSpace(v))
	if machineIDPattern.MatchString(v) {
		return v
	}
	return ""
}

func reportedHostname(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 253 || !utf8.ValidString(v) || strings.IndexFunc(v, unicode.IsControl) >= 0 {
		return ""
	}
	return v
}
