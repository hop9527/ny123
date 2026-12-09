package agent

import (
	"bufio"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func readRawResponse(t *testing.T, conn net.Conn) (*http.Response, string) {
	t.Helper()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	var body strings.Builder
	buf := make([]byte, 64)
	for {
		n, err := response.Body.Read(buf)
		body.Write(buf[:n])
		if err != nil {
			break
		}
	}
	response.Body.Close()
	return response, body.String()
}

func TestRawResponseKeepsKnownContentLength(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		w := &rawResponse{conn: server, header: http.Header{}}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Length", "4")
		w.WriteHeader(404)
		w.Write([]byte("gone"))
		w.finish()
	}()
	response, body := readRawResponse(t, client)
	if response.StatusCode != 404 || body != "gone" {
		t.Fatalf("status %d body %q", response.StatusCode, body)
	}
	if response.Header.Get("Date") == "" {
		t.Fatal("response has no Date header")
	}
	if len(response.TransferEncoding) != 0 {
		t.Fatalf("response was %v despite a known length", response.TransferEncoding)
	}
	if !response.Close {
		t.Fatal("response does not close")
	}
}

func TestRawResponseChunksWithoutLength(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	go func() {
		defer server.Close()
		w := &rawResponse{conn: server, header: http.Header{}}
		w.WriteHeader(200)
		w.Write([]byte("stream"))
		w.finish()
	}()
	response, body := readRawResponse(t, client)
	if response.StatusCode != 200 || body != "stream" {
		t.Fatalf("status %d body %q", response.StatusCode, body)
	}
	if len(response.TransferEncoding) != 1 || response.TransferEncoding[0] != "chunked" {
		t.Fatalf("response without a length was %v", response.TransferEncoding)
	}
}

func TestOrdinary404LooksLikeAnOriginServer(t *testing.T) {
	recorder := httptest.NewRecorder()
	ordinary404(recorder, httptest.NewRequest("GET", "/", nil))
	if recorder.Code != 404 {
		t.Fatalf("status %d", recorder.Code)
	}
	if got := recorder.Header().Get("Content-Type"); got != "text/html; charset=utf-8" {
		t.Fatalf("content type %q", got)
	}
	if recorder.Header().Get("Content-Length") == "" {
		t.Fatal("404 page has no Content-Length")
	}
	if recorder.Header().Get("Date") == "" {
		t.Fatal("404 page has no Date")
	}
	if !strings.Contains(recorder.Body.String(), "404") {
		t.Fatalf("404 body %q", recorder.Body.String())
	}
}
