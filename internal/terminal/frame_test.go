package terminal

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	payloads := [][]byte{nil, []byte("ls -la\r"), bytes.Repeat([]byte{0xff}, MaxPayload)}
	for i, p := range payloads {
		if err := WriteFrame(&buf, byte(i+1), p); err != nil {
			t.Fatal(err)
		}
	}
	for i, want := range payloads {
		typ, got, err := ReadFrame(&buf)
		if err != nil || typ != byte(i+1) || !bytes.Equal(got, want) {
			t.Fatalf("frame %d: type %d, %d bytes, %v", i, typ, len(got), err)
		}
	}
	if _, _, err := ReadFrame(&buf); err != io.EOF {
		t.Fatalf("end of stream: %v", err)
	}
}

func TestFrameLimits(t *testing.T) {
	if err := WriteFrame(io.Discard, FrameOutput, make([]byte, MaxPayload+1)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized write: %v", err)
	}
	header := []byte{FrameInput, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(header[1:], MaxPayload+1)
	if _, _, err := ReadFrame(bytes.NewReader(header)); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("oversized read: %v", err)
	}
	truncated := []byte{FrameInput, 0, 0, 0, 5, 'a', 'b'}
	if _, _, err := ReadFrame(bytes.NewReader(truncated)); err != io.ErrUnexpectedEOF {
		t.Fatalf("truncated payload: %v", err)
	}
	if _, _, err := ReadFrame(bytes.NewReader([]byte{FrameInput, 0})); err != io.ErrUnexpectedEOF {
		t.Fatalf("truncated header: %v", err)
	}
}

func TestResizePayload(t *testing.T) {
	cols, rows, ok := ParseResize(ResizePayload(132, 43))
	if !ok || cols != 132 || rows != 43 {
		t.Fatalf("resize %d x %d %v", cols, rows, ok)
	}
	if cols, rows, ok = ParseResize(ResizePayload(0, 65535)); !ok || cols != 1 || rows != 1000 {
		t.Fatalf("sizes not clamped: %d x %d", cols, rows)
	}
	if _, _, ok = ParseResize([]byte{1, 2, 3}); ok {
		t.Fatal("short resize accepted")
	}
}
