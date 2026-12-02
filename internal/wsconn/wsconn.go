// Package wsconn carries messages over WebSocket connections between the
// panel, its Agents and browsers. It wraps golang.org/x/net/websocket with the
// parts that package leaves out: proxy-aware TLS dialing, origin checks,
// telling text from binary messages, and clearing the deadlines the HTTP
// server leaves on a hijacked connection.
package wsconn

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/net/proxy"
	"golang.org/x/net/websocket"
)

// Conn is a WebSocket connection. Send and Receive may be used concurrently
// with each other.
type Conn = websocket.Conn

// DefaultMaxMessage bounds received messages unless a caller sets
// Conn.MaxPayloadBytes itself.
const DefaultMaxMessage = 1 << 20

// handshakeTimeout bounds dialing, proxying, TLS and the upgrade when the
// context has no earlier deadline.
const handshakeTimeout = 15 * time.Second

// Overridden by tests.
var (
	proxyForRequest = http.ProxyFromEnvironment
	rootCAs         *x509.CertPool // nil: system roots
)

// Dial opens a client connection to rawURL (ws:// or wss://). It honours
// HTTPS_PROXY, HTTP_PROXY and NO_PROXY (HTTP CONNECT) and ALL_PROXY with a
// socks5 URL, like the gRPC client does for its endpoints.
func Dial(ctx context.Context, rawURL string, header http.Header) (*Conn, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, err
	}
	secure := u.Scheme == "wss"
	if !secure && u.Scheme != "ws" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return nil, errors.New("WebSocket URL must be ws:// or wss://host[:port][/path]")
	}
	port := u.Port()
	if port == "" {
		port = "80"
		if secure {
			port = "443"
		}
	}
	address := net.JoinHostPort(u.Hostname(), port)
	if _, ok := ctx.Deadline(); !ok {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, handshakeTimeout)
		defer cancel()
	}
	deadline, _ := ctx.Deadline()

	origin := "http://" + u.Host
	if secure {
		origin = "https://" + u.Host
	}
	conn, err := dialThroughProxy(ctx, origin+u.EscapedPath(), address)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	_ = conn.SetDeadline(deadline)
	if secure {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), RootCAs: rootCAs, MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}})
		if err = tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = tlsConn
	}
	config, err := websocket.NewConfig(rawURL, origin)
	if err != nil {
		conn.Close()
		return nil, err
	}
	for k, v := range header {
		config.Header[k] = append([]string(nil), v...)
	}
	ws, err := websocket.NewClient(config, conn)
	if err != nil {
		conn.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("WebSocket handshake with %s: %w", u.Host, err)
	}
	if !stop() {
		ws.Close()
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})
	ws.PayloadType = websocket.BinaryFrame
	ws.MaxPayloadBytes = DefaultMaxMessage
	return ws, nil
}

func dialThroughProxy(ctx context.Context, httpURL, address string) (net.Conn, error) {
	var direct net.Dialer
	req, err := http.NewRequest(http.MethodGet, httpURL, nil)
	if err != nil {
		return nil, err
	}
	proxyURL, err := proxyForRequest(req)
	if err != nil {
		return nil, err
	}
	if proxyURL == nil {
		return direct.DialContext(ctx, "tcp", address)
	}
	switch proxyURL.Scheme {
	case "socks5", "socks5h":
		d, err := proxy.FromURL(proxyURL, &direct)
		if err != nil {
			return nil, err
		}
		if cd, ok := d.(proxy.ContextDialer); ok {
			return cd.DialContext(ctx, "tcp", address)
		}
		return d.Dial("tcp", address)
	case "http", "https":
	default:
		return nil, fmt.Errorf("unsupported proxy scheme %q", proxyURL.Scheme)
	}
	proxyAddress := proxyURL.Host
	if proxyURL.Port() == "" {
		proxyAddress = net.JoinHostPort(proxyURL.Hostname(), map[string]string{"http": "80", "https": "443"}[proxyURL.Scheme])
	}
	conn, err := direct.DialContext(ctx, "tcp", proxyAddress)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if proxyURL.Scheme == "https" {
		tlsConn := tls.Client(conn, &tls.Config{ServerName: proxyURL.Hostname(), MinVersion: tls.VersionTLS12})
		if err = tlsConn.HandshakeContext(ctx); err != nil {
			conn.Close()
			return nil, err
		}
		conn = tlsConn
	}
	connect := &http.Request{Method: http.MethodConnect, URL: &url.URL{Opaque: address}, Host: address, Header: http.Header{}}
	if user := proxyURL.User; user != nil {
		password, _ := user.Password()
		connect.Header.Set("Proxy-Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(user.Username()+":"+password)))
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err = connect.Write(conn); err != nil {
		conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	resp, err := http.ReadResponse(reader, connect)
	if err != nil {
		conn.Close()
		return nil, err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		conn.Close()
		return nil, fmt.Errorf("proxy refused CONNECT %s: %s", address, resp.Status)
	}
	if !stop() {
		conn.Close()
		return nil, ctx.Err()
	}
	_ = conn.SetDeadline(time.Time{})
	if reader.Buffered() > 0 {
		return &bufferedConn{Conn: conn, reader: reader}, nil
	}
	return conn, nil
}

// bufferedConn returns bytes the proxy sent after its CONNECT reply first.
type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// AcceptOptions configures Accept.
type AcceptOptions struct {
	// SameOrigin requires a browser Origin whose host is the request's host.
	// Browser endpoints must set it: a WebSocket upgrade is a GET request and
	// carries the session cookie from any site.
	SameOrigin bool
	// MaxMessage bounds received messages; DefaultMaxMessage when zero.
	MaxMessage int
}

// Accept upgrades the request and runs handler with the connection, which is
// closed when handler returns.
func Accept(w http.ResponseWriter, r *http.Request, opts AcceptOptions, handler func(*Conn)) {
	if _, ok := w.(http.Hijacker); !ok || !Upgrade(r) {
		http.Error(w, "WebSocket upgrade over HTTP/1.1 required", http.StatusBadRequest)
		return
	}
	server := websocket.Server{
		Handshake: func(_ *websocket.Config, r *http.Request) error {
			if opts.SameOrigin && !sameOrigin(r) {
				return errors.New("cross-origin WebSocket refused")
			}
			return nil
		},
		Handler: func(ws *Conn) {
			// The HTTP server's read and write timeouts are still set on the
			// hijacked connection.
			_ = ws.SetDeadline(time.Time{})
			ws.PayloadType = websocket.BinaryFrame
			ws.MaxPayloadBytes = DefaultMaxMessage
			if opts.MaxMessage > 0 {
				ws.MaxPayloadBytes = opts.MaxMessage
			}
			handler(ws)
		},
	}
	server.ServeHTTP(w, r)
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" || origin == "null" {
		return false
	}
	u, err := url.Parse(origin)
	return err == nil && (u.Scheme == "https" || u.Scheme == "http") && strings.EqualFold(u.Host, r.Host)
}

type message struct {
	data []byte
	text bool
}

var codec = websocket.Codec{
	Marshal: func(v any) ([]byte, byte, error) {
		m := v.(message)
		if m.text {
			return m.data, websocket.TextFrame, nil
		}
		return m.data, websocket.BinaryFrame, nil
	},
	Unmarshal: func(data []byte, payloadType byte, v any) error {
		m := v.(*message)
		m.data, m.text = data, payloadType == websocket.TextFrame
		return nil
	},
}

// Receive reads the next message. text reports a text frame.
func Receive(ws *Conn) (data []byte, text bool, err error) {
	var m message
	err = codec.Receive(ws, &m)
	return m.data, m.text, err
}

// SendBinary writes one binary message.
func SendBinary(ws *Conn, data []byte) error { return codec.Send(ws, message{data: data}) }

// CloseNow closes ws within about a second. Close first writes a close
// frame, which waits for any write in progress: with a peer that stopped
// reading, both would wait until TCP gives up, minutes later. The deadline
// makes such a write fail instead. Safe to call while a Send is in progress.
func CloseNow(ws *Conn) error {
	_ = ws.SetWriteDeadline(time.Now().Add(time.Second))
	return ws.Close()
}

// SendText writes one text message.
func SendText(ws *Conn, text string) error {
	return codec.Send(ws, message{data: []byte(text), text: true})
}

// Upgrade reports whether r asks for a WebSocket upgrade.
func Upgrade(r *http.Request) bool {
	return strings.EqualFold(r.Header.Get("Upgrade"), "websocket")
}
