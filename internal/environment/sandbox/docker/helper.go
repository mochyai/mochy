package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

// helper runs argv (no shell unless argv names one) in the container to
// completion, with stdin fed from in, bounded by TaskTimeout when ctx has
// no deadline. Output past MaxOutputBytes is cut. The exit is the exec's
// own, learned as waitExec learns it once output ended.
func (p *Provider) helper(ctx context.Context, cid string, argv []string, in []byte) (posix.ExecResult, error) {
	runCtx, cancel := p.withTaskTimeout(ctx)
	defer cancel()
	out := posix.NewLimitedWriter(p.cfg.MaxOutputBytes)
	stderr, code, truncated, err := p.execStream(ctx, runCtx, cid, argv, in, out, false)
	if err != nil {
		return posix.ExecResult{}, err
	}
	return posix.ExecResult{Stdout: out.Bytes(), Stderr: stderr, Truncated: truncated || out.Truncated(), Code: code}, nil
}

// shStream runs a container script with an independent timeout budget,
// streaming stdout directly into outW without buffering the whole output.
// Returning posix.ErrStopStream from outW or hitting timeout while ctx is
// still live returns truncated=true and code=0.
func (p *Provider) shStream(ctx context.Context, cid, script string, timeout time.Duration, in []byte, outW io.Writer, args ...string) (stderr []byte, code int, truncated bool, err error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return p.execStream(ctx, runCtx, cid, append([]string{"sh", "-c", script, "mochy-execenv"}, args...), in, outW, true)
}

func (p *Provider) execStream(callerCtx, runCtx context.Context, cid string, argv []string, in []byte, outW io.Writer, allowPartial bool) (stderr []byte, code int, truncated bool, err error) {
	ex, err := p.cli.ExecCreate(runCtx, cid, client.ExecCreateOptions{
		Cmd: argv, AttachStdin: in != nil, AttachStdout: true, AttachStderr: true,
	})
	if err != nil {
		return nil, -1, false, classify(err)
	}
	att, err := p.cli.ExecAttach(runCtx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return nil, -1, false, classify(err)
	}
	var closeOnce sync.Once
	closeConn := func() { closeOnce.Do(att.Close) }
	defer closeConn()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-runCtx.Done():
			closeConn()
		case <-done:
		}
	}()
	writeErr := make(chan error, 1)
	if in != nil {
		go func() {
			_, err := att.Conn.Write(in)
			if cerr := att.CloseWrite(); err == nil {
				err = cerr
			}
			writeErr <- err
		}()
	} else {
		writeErr <- nil
	}
	errOut := posix.NewLimitedWriter(64 << 10)
	_, copyErr := stdcopy.StdCopy(outW, errOut, att.Reader)
	if errors.Is(copyErr, posix.ErrStopStream) {
		closeConn()
		if err := callerCtx.Err(); err != nil {
			return nil, -1, false, err
		}
		return errOut.Bytes(), 0, true, nil
	}
	if err := runCtx.Err(); err != nil {
		if allowPartial && callerCtx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return errOut.Bytes(), 0, true, nil
		}
		return nil, -1, false, err
	}
	if copyErr != nil && copyErr != io.EOF {
		return nil, -1, false, fmt.Errorf("docker: read exec output: %w", classify(copyErr))
	}
	if err := <-writeErr; err != nil {
		return nil, -1, false, fmt.Errorf("docker: write exec input: %w", classify(err))
	}
	code, err = p.execExit(runCtx, ex.ID)
	if err != nil {
		return nil, -1, false, err
	}
	return errOut.Bytes(), code, false, nil
}

// execExit is the exit code of an exec whose output ended. An inspection
// that already finds it ended needs no subscription; otherwise the wait
// subscribes before it inspects again.
func (p *Provider) execExit(ctx context.Context, execID string) (int, error) {
	inspect, err := p.cli.ExecInspect(ctx, execID, client.ExecInspectOptions{})
	if err != nil {
		return -1, classify(err)
	}
	if execEnded(inspect) {
		return inspect.ExitCode, nil
	}
	eof := make(chan struct{})
	close(eof)
	code, err := waitExec(ctx, p.cli, execID, eof)
	if errors.Is(err, errContainerGone) {
		return -1, fmt.Errorf("%w: %v", execenv.ErrNotFound, err)
	}
	return code, classify(err)
}

// sh runs a script of this package with args through the container's sh.
func (p *Provider) sh(ctx context.Context, cid, script string, in []byte, args ...string) (posix.ExecResult, error) {
	return p.helper(ctx, cid, append([]string{"sh", "-c", script, "mochy-execenv"}, args...), in)
}
