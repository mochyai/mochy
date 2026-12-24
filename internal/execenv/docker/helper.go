package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
)

// limitedWriter caps the bytes it keeps. When data is discarded, String
// appends a marker so a reader (the model included) knows output was cut.
type limitedWriter struct {
	buf       bytes.Buffer
	max       int
	truncated bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	n := len(p) // the io.Writer contract counts what was offered
	remaining := w.max - w.buf.Len()
	if remaining <= 0 {
		if n > 0 {
			w.truncated = true
		}
		return n, nil
	}
	if n > remaining {
		w.truncated = true
		p = p[:remaining]
	}
	w.buf.Write(p)
	return n, nil
}

// String returns what was kept. After a cut it drops an incomplete rune the
// cut left at the end, then adds the ASCII marker.
func (w *limitedWriter) String() string {
	if !w.truncated {
		return w.buf.String()
	}
	data := w.buf.Bytes()
	if len(data) > 0 {
		start := len(data) - 1
		for start > 0 && !utf8.RuneStart(data[start]) {
			start--
		}
		if !utf8.FullRune(data[start:]) {
			data = data[:start]
		}
	}
	return string(data) + "\n... [output truncated]"
}

// errStopStream is returned by a streaming stdout io.Writer passed to
// execStream to stop reading early cleanly (reported as truncated=true).
var errStopStream = errors.New("docker: stop stream")

// helperResult is one helper command's outcome.
type helperResult struct {
	stdout, stderr []byte
	truncated      bool
	code           int
}

// helper runs argv (no shell unless argv names one) in the container to
// completion, with stdin fed from in, bounded by TaskTimeout when ctx has
// no deadline. Output past MaxOutputBytes is cut. The exit is the exec's
// own, learned as waitExec learns it once output ended.
func (p *Provider) helper(ctx context.Context, cid string, argv []string, in []byte) (helperResult, error) {
	runCtx, cancel := p.withTaskTimeout(ctx)
	defer cancel()
	out := &limitedWriter{max: p.cfg.MaxOutputBytes}
	stderr, code, truncated, err := p.execStream(ctx, runCtx, cid, argv, in, out, false)
	if err != nil {
		return helperResult{}, err
	}
	return helperResult{stdout: out.buf.Bytes(), stderr: stderr, truncated: truncated || out.truncated, code: code}, nil
}

// shStream runs a container script with an independent timeout budget,
// streaming stdout directly into outW without buffering the whole output.
// Returning errStopStream from outW or hitting timeout while ctx is still live
// returns truncated=true and code=0.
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
	errOut := &limitedWriter{max: 64 << 10}
	_, copyErr := stdcopy.StdCopy(outW, errOut, att.Reader)
	if errors.Is(copyErr, errStopStream) {
		closeConn()
		if err := callerCtx.Err(); err != nil {
			return nil, -1, false, err
		}
		return errOut.buf.Bytes(), 0, true, nil
	}
	if err := runCtx.Err(); err != nil {
		if allowPartial && callerCtx.Err() == nil && errors.Is(err, context.DeadlineExceeded) {
			return errOut.buf.Bytes(), 0, true, nil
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
	return errOut.buf.Bytes(), code, false, nil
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
func (p *Provider) sh(ctx context.Context, cid, script string, in []byte, args ...string) (helperResult, error) {
	return p.helper(ctx, cid, append([]string{"sh", "-c", script, "mochy-execenv"}, args...), in)
}
