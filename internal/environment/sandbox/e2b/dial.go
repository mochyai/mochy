package e2b

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"strings"
	"time"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

// DialLoopback opens a raw TCP connection to 127.0.0.1:<port> (falling back to
// [::1]:<port> on ECONNREFUSED) inside the E2B microVM via envd + staged
// mochy-helper dial <port>, keeping allowPublicTraffic=false.
func (p *Provider) DialLoopback(ctx context.Context, ref execenv.Ref, port uint16) (net.Conn, error) {
	if port == 0 {
		return nil, fmt.Errorf("e2b: invalid loopback port 0")
	}
	detail, err := p.inspectOwned(ctx, ref)
	if err != nil {
		return nil, err
	}
	if detail.State != "running" {
		return nil, fmt.Errorf("%w: sandbox %s is %s", execenv.ErrUnavailable, detail.SandboxID, detail.State)
	}
	conn := p.cacheFromDetail(detail)
	p.maybeExtendTTL(ctx, conn)
	hasHelper, err := p.ensureHelper(ctx, conn)
	if err != nil {
		return nil, err
	}
	if !hasHelper {
		return nil, fmt.Errorf("%w: mochy-helper is not available for loopback dial", execenv.ErrUnsupported)
	}

	streamCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	stream, err := p.envdOpenStream(streamCtx, conn, "/process.Process/Start", envdStartReq{
		Process: envdProcessConfig{
			Cmd:  sandboxhelper.HelperBinPath,
			Args: []string{"dial", strconv.Itoa(int(port))},
		},
		Stdin: true,
	})
	if err != nil {
		cancel()
		return nil, err
	}

	return p.attachFramedDial(ctx, streamCtx, conn, stream, cancel, port)
}

func (p *Provider) attachFramedDial(ctx, streamCtx context.Context, conn sandboxConn, stream *envdStream, cancel context.CancelFunc, port uint16) (net.Conn, error) {
	outR, outW := io.Pipe()
	stderrBuf := posix.NewLimitedWriter(sandboxhelper.DialStderrCap)
	pidCh := make(chan uint32, 1)
	pumpDone := make(chan struct{})

	go func() {
		defer close(pumpDone)
		defer cancel()
		defer stream.Close()
		defer func() {
			if r := recover(); r != nil {
				outW.CloseWithError(fmt.Errorf("e2b: dial pump panic: %v", r))
			}
		}()
		pidSent := false
		for {
			ev, err := stream.Next()
			if errors.Is(err, io.EOF) {
				outW.Close()
				return
			}
			if err != nil {
				outW.CloseWithError(err)
				return
			}
			if ev.Start != nil && !pidSent {
				pidSent = true
				pidCh <- ev.Start.PID
			}
			if ev.Data != nil {
				if ev.Data.Stdout != "" {
					raw, derr := base64.StdEncoding.DecodeString(ev.Data.Stdout)
					if derr != nil {
						outW.CloseWithError(derr)
						return
					}
					if _, werr := outW.Write(raw); werr != nil {
						return
					}
				}
				if ev.Data.Stderr != "" {
					raw, derr := base64.StdEncoding.DecodeString(ev.Data.Stderr)
					if derr != nil {
						p.log.WarnContext(context.WithoutCancel(ctx), "e2b: dial stderr base64 decode failed", "sandbox", conn.sandboxID, "err", derr)
					} else {
						_, _ = stderrBuf.Write(raw) // limitedWriter never fails
					}
				}
			}
			if ev.End != nil {
				outW.Close()
				return
			}
		}
	}()
	p.startStreamKeepAlive(streamCtx, conn.sandboxID)

	closeTransport := func() {
		cancel()
		_ = stream.Close()
	}

	var pid uint32
	select {
	case pid = <-pidCh:
	case <-pumpDone:
		closeTransport()
		_ = outR.Close()
		msg := strings.TrimSpace(stderrBuf.String())
		if msg != "" {
			return nil, fmt.Errorf("e2b: dial %s:%d: process exited before start: %s", conn.sandboxID, port, msg)
		}
		return nil, fmt.Errorf("e2b: dial %s:%d: process exited before start", conn.sandboxID, port)
	case <-ctx.Done():
		closeTransport()
		_ = outR.Close()
		<-pumpDone
		return nil, ctx.Err()
	}

	remote, err := sandboxhelper.Handshake(
		ctx,
		outR,
		closeTransport,
		pumpDone,
		func() string { return stderrBuf.String() },
		fmt.Sprintf("e2b: dial %s:%d", conn.sandboxID, port),
	)
	if err != nil {
		return nil, err
	}
	if remote == "" {
		remote = net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
	}

	return sandboxhelper.NewFramedConn(sandboxhelper.Transport{
		ReadOut: outR,
		WriteFrame: func(wctx context.Context, frame []byte) error {
			p.touchTTL(wctx, conn.sandboxID)
			return p.envdSendInput(wctx, conn, pid, frame, nil)
		},
		CloseWrite: func(wctx context.Context) error {
			return p.envdCloseStdin(wctx, conn, pid)
		},
		Close: func() {
			sigCtx, sigCancel := context.WithTimeout(context.Background(), 2*time.Second)
			if serr := p.envdSendSignal(sigCtx, conn, pid, "SIGNAL_SIGKILL"); serr != nil {
				p.log.DebugContext(sigCtx, "e2b: dial helper SIGKILL failed", "sandbox", conn.sandboxID, "pid", pid, "err", serr)
			}
			sigCancel()
			cancel()
			_ = outR.Close()
			_ = stream.Close()
		},
		Done:       pumpDone,
		LocalAddr:  sandboxhelper.DialAddr("e2b:" + conn.sandboxID),
		RemoteAddr: sandboxhelper.DialAddr(remote),
		Clock:      p.clock,
	}), nil
}
