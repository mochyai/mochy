package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"sync"
	"syscall"
	"time"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
)

const (
	dialChunkSize = sandboxhelper.DialWriteChunk
	dialTimeout   = 10 * time.Second
)

func dialLoopbackPort(ctx context.Context, port uint16) (net.Conn, error) {
	dialCtx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	var d net.Dialer
	p := strconv.Itoa(int(port))
	conn, err := d.DialContext(dialCtx, "tcp4", net.JoinHostPort("127.0.0.1", p))
	if err == nil {
		return conn, nil
	}
	if !errors.Is(err, syscall.ECONNREFUSED) {
		return nil, err
	}
	return d.DialContext(dialCtx, "tcp6", net.JoinHostPort("::1", p))
}

func runDial(ctx context.Context, args []string, stdin io.Reader, stdout io.Writer) error {
	var outMu sync.Mutex
	if len(args) != 1 {
		err := errors.New("usage: sandbox-helper dial <port>")
		_ = sandboxhelper.WriteFrame(stdout, &outMu, sandboxhelper.FrameErr, []byte(err.Error())) // best-effort error frame
		return err
	}
	portNum, err := strconv.ParseUint(args[0], 10, 16)
	if err != nil || portNum == 0 {
		err = fmt.Errorf("invalid port %q", args[0])
		_ = sandboxhelper.WriteFrame(stdout, &outMu, sandboxhelper.FrameErr, []byte(err.Error())) // best-effort error frame
		return err
	}
	conn, err := dialLoopbackPort(ctx, uint16(portNum))
	if err != nil {
		_ = sandboxhelper.WriteFrame(stdout, &outMu, sandboxhelper.FrameErr, []byte(err.Error())) // best-effort error frame
		return err
	}
	defer conn.Close()

	if err := sandboxhelper.WriteFrame(stdout, &outMu, sandboxhelper.FrameOK, []byte(conn.RemoteAddr().String())); err != nil {
		return err
	}
	return relayFramed(ctx, conn, stdin, stdout, &outMu)
}

func relayFramed(ctx context.Context, conn net.Conn, stdin io.Reader, stdout io.Writer, outMu *sync.Mutex) error {
	done := make(chan struct{})
	defer close(done)
	go func() {
		defer recoverNoPanic()
		select {
		case <-ctx.Done():
			conn.Close()
		case <-done:
		}
	}()

	errCh := make(chan error, 2)
	// TCP -> stdout frames.
	go func() {
		defer func() {
			if r := recover(); r != nil {
				errCh <- fmt.Errorf("tcp reader panic: %v", r)
			}
		}()
		buf := make([]byte, dialChunkSize)
		for {
			n, rerr := conn.Read(buf)
			if n > 0 {
				if werr := sandboxhelper.WriteFrame(stdout, outMu, sandboxhelper.FrameData, buf[:n]); werr != nil {
					conn.Close()
					errCh <- werr
					return
				}
			}
			if rerr != nil {
				if errors.Is(rerr, io.EOF) {
					errCh <- sandboxhelper.WriteFrame(stdout, outMu, sandboxhelper.FrameEOF, nil)
					return
				}
				// Ignore errors caused by orderly teardown once ctx/stdin closes.
				if errors.Is(rerr, net.ErrClosed) {
					errCh <- nil
					return
				}
				_ = sandboxhelper.WriteFrame(stdout, outMu, sandboxhelper.FrameEOF, nil) // signal read end to peer
				errCh <- rerr
				return
			}
		}
	}()

	// stdin frames -> TCP.
	go func() {
		defer func() {
			if r := recover(); r != nil {
				errCh <- fmt.Errorf("stdin reader panic: %v", r)
			}
		}()
		for {
			typ, payload, rerr := sandboxhelper.ReadFrame(stdin)
			if rerr != nil {
				if errors.Is(rerr, io.EOF) || errors.Is(rerr, io.ErrUnexpectedEOF) {
					closeWrite(conn)
					errCh <- nil
					return
				}
				conn.Close()
				errCh <- rerr
				return
			}
			switch typ {
			case sandboxhelper.FrameData:
				if len(payload) > 0 {
					if _, werr := conn.Write(payload); werr != nil {
						errCh <- werr
						return
					}
				}
			case sandboxhelper.FrameEOF:
				closeWrite(conn)
				errCh <- nil
				return
			default:
				conn.Close()
				errCh <- fmt.Errorf("unexpected frame type 0x%02x", typ)
				return
			}
		}
	}()

	err1 := <-errCh
	err2 := <-errCh
	if err1 != nil {
		return err1
	}
	return err2
}

func closeWrite(conn net.Conn) {
	if cw, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite() // best-effort half-close
	}
}

func recoverNoPanic() {
	_ = recover() // keep helper teardown from crashing the process
}
