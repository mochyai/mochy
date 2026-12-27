package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

// DialLoopback opens a TCP connection to 127.0.0.1:<port> (falling back to
// [::1]:<port> on ECONNREFUSED) inside ref's running container via the framed
// mochy-helper dial subcommand.
func (p *Provider) DialLoopback(ctx context.Context, ref execenv.Ref, port uint16) (net.Conn, error) {
	if port == 0 {
		return nil, fmt.Errorf("docker: invalid loopback port 0")
	}
	c, err := p.container(ctx, ref)
	if err != nil {
		return nil, err
	}
	if !c.State.Running {
		return nil, fmt.Errorf("%w: container %s is not running", execenv.ErrUnavailable, c.ID)
	}
	hasHelper, err := p.ensureHelper(ctx, c.ID)
	if err != nil {
		return nil, err
	}
	if !hasHelper {
		return nil, fmt.Errorf("%w: mochy-helper is not available for loopback dial", execenv.ErrUnsupported)
	}
	ex, err := p.cli.ExecCreate(ctx, c.ID, client.ExecCreateOptions{
		Cmd:          []string{helperBinPath, "dial", strconv.Itoa(int(port))},
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return nil, classify(err)
	}
	att, err := p.cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, classify(err)
	}
	return p.attachFramedDial(ctx, att.HijackedResponse, c.ID, port)
}

func (p *Provider) attachFramedDial(ctx context.Context, att client.HijackedResponse, cid string, port uint16) (net.Conn, error) {
	outR, outW := io.Pipe()
	stderrBuf := posix.NewLimitedWriter(sandboxhelper.DialStderrCap)
	demuxDone := make(chan struct{})

	go func() {
		defer close(demuxDone)
		defer func() {
			if r := recover(); r != nil {
				outW.CloseWithError(fmt.Errorf("docker: dial demux panic: %v", r))
			}
		}()
		_, copyErr := stdcopy.StdCopy(outW, stderrBuf, att.Reader)
		if copyErr != nil && !errors.Is(copyErr, io.EOF) {
			outW.CloseWithError(copyErr)
			return
		}
		outW.Close()
	}()

	shortID := cid[:min(12, len(cid))]
	label := fmt.Sprintf("docker: dial %s:%d", shortID, port)
	remoteAddr, err := sandboxhelper.Handshake(
		ctx,
		outR,
		func() { att.Close() },
		demuxDone,
		func() string { return stderrBuf.String() },
		label,
	)
	if err != nil {
		return nil, err
	}
	if remoteAddr == "" {
		remoteAddr = net.JoinHostPort("127.0.0.1", strconv.Itoa(int(port)))
	}

	return sandboxhelper.NewFramedConn(sandboxhelper.Transport{
		ReadOut: outR,
		WriteFrame: func(wctx context.Context, frame []byte) error {
			if err := wctx.Err(); err != nil {
				return err
			}
			if dl, ok := wctx.Deadline(); ok {
				if err := att.Conn.SetWriteDeadline(dl); err != nil {
					return err
				}
				defer func() {
					_ = att.Conn.SetWriteDeadline(time.Time{}) // best-effort deadline reset after write
				}()
			}
			_, werr := att.Conn.Write(frame)
			return werr
		},
		CloseWrite: func(_ context.Context) error {
			return att.CloseWrite()
		},
		Close: func() {
			att.Close()
			_ = outR.Close()
		},
		Done:       demuxDone,
		LocalAddr:  sandboxhelper.DialAddr("docker:" + shortID),
		RemoteAddr: sandboxhelper.DialAddr(remoteAddr),
		Clock:      p.clock,
	}), nil
}
