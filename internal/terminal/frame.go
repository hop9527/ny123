// Package terminal is the node side of the web terminal. The Agent runs as an
// unprivileged user, so it cannot open a useful shell itself: a separate root
// helper, started by systemd for each connection to its socket, opens a root
// login shell on a pseudo-terminal, but only for a ticket the panel signed.
// The Agent relays the helper's frames to the panel and never sees a key that
// could open a shell by itself.
package terminal

import (
	"encoding/binary"
	"errors"
	"io"
)

// Frame types on the helper socket. Each frame is one type byte, a four-byte
// big-endian payload length and the payload.
const (
	FrameTicket    byte = 1 // Agent -> helper, first frame: the panel's ticket
	FrameInput     byte = 2 // Agent -> helper: bytes typed into the terminal
	FrameResize    byte = 3 // Agent -> helper: columns and rows, u16 each
	FrameOutput    byte = 4 // helper -> Agent: terminal output
	FrameExit      byte = 5 // helper -> Agent: the shell ended (text)
	FrameError     byte = 6 // helper -> Agent: the session failed (text)
	FrameKeepalive byte = 7 // either way; ignored
)

// MaxPayload bounds the payload of one frame.
const MaxPayload = 64 << 10

// ErrFrameTooLarge reports a frame whose payload exceeds MaxPayload.
var ErrFrameTooLarge = errors.New("terminal frame exceeds 64 KiB")

// WriteFrame writes one frame with a single Write call. Callers that share a
// writer must serialize their calls.
func WriteFrame(w io.Writer, typ byte, payload []byte) error {
	if len(payload) > MaxPayload {
		return ErrFrameTooLarge
	}
	buf := make([]byte, 5+len(payload))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(payload)))
	copy(buf[5:], payload)
	_, err := w.Write(buf)
	return err
}

// ReadFrame reads one frame. A connection closed between frames returns
// io.EOF; one closed inside a frame returns io.ErrUnexpectedEOF.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(header[1:])
	if n > MaxPayload {
		return 0, nil, ErrFrameTooLarge
	}
	payload := make([]byte, n)
	if _, err := io.ReadFull(r, payload); err != nil {
		if errors.Is(err, io.EOF) {
			err = io.ErrUnexpectedEOF
		}
		return 0, nil, err
	}
	return header[0], payload, nil
}

// ResizePayload encodes a terminal size.
func ResizePayload(cols, rows uint16) []byte {
	var p [4]byte
	binary.BigEndian.PutUint16(p[:2], cols)
	binary.BigEndian.PutUint16(p[2:], rows)
	return p[:]
}

// ParseResize decodes a terminal size. Sizes are clamped to 1..1000 so a
// hostile size cannot make programs allocate huge screens.
func ParseResize(p []byte) (cols, rows uint16, ok bool) {
	if len(p) != 4 {
		return 0, 0, false
	}
	clamp := func(v uint16) uint16 { return min(max(v, 1), 1000) }
	return clamp(binary.BigEndian.Uint16(p[:2])), clamp(binary.BigEndian.Uint16(p[2:])), true
}
