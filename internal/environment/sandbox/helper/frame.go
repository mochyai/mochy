// Package helper provides the shared protocol codec, framed loopback
// net.Conn, helper staging/lookup, browser path filtering, grep DTOs, and
// startup hook script shared by cmd/sandbox-helper, environment/sandbox/docker,
// and environment/sandbox/e2b.
package helper

import (
	"encoding/binary"
	"fmt"
	"io"
	"sync"
)

// Binary frame protocol over stdio for loopback TCP tunneling:
//
//	[type:1][length:4 big-endian][payload:length]
const (
	FrameOK   byte = 0x01
	FrameErr  byte = 0x02
	FrameData byte = 0x03
	FrameEOF  byte = 0x04

	MaxFramePayload = 1 << 20
	DialWriteChunk  = 32 << 10
	DialStderrCap   = 4 << 10
)

// EncodeFrame serializes one framed message into a single contiguous buffer.
func EncodeFrame(typ byte, payload []byte) []byte {
	buf := make([]byte, 5+len(payload))
	buf[0] = typ
	binary.BigEndian.PutUint32(buf[1:5], uint32(len(payload)))
	copy(buf[5:], payload)
	return buf
}

// WriteFrame writes a single framed message to w while holding mu (if non-nil).
func WriteFrame(w io.Writer, mu *sync.Mutex, typ byte, payload []byte) error {
	var hdr [5]byte
	hdr[0] = typ
	binary.BigEndian.PutUint32(hdr[1:], uint32(len(payload)))
	if mu != nil {
		mu.Lock()
		defer mu.Unlock()
	}
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		_, err := w.Write(payload)
		return err
	}
	return nil
}

// ReadFrame reads one framed message from r, enforcing MaxFramePayload.
func ReadFrame(r io.Reader) (byte, []byte, error) {
	var hdr [5]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		return 0, nil, err
	}
	n := binary.BigEndian.Uint32(hdr[1:])
	if n > MaxFramePayload {
		return 0, nil, fmt.Errorf("frame payload %d exceeds limit %d", n, MaxFramePayload)
	}
	var payload []byte
	if n > 0 {
		payload = make([]byte, n)
		if _, err := io.ReadFull(r, payload); err != nil {
			return 0, nil, err
		}
	}
	return hdr[0], payload, nil
}

// DialAddr is a simple net.Addr value representing a tunneled loopback endpoint.
type DialAddr string

func (a DialAddr) Network() string { return "tcp" }
func (a DialAddr) String() string  { return string(a) }
