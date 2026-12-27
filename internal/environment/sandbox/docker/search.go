package docker

import (
	"context"
	"fmt"
	"io"
	"sync"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

var _ execenv.Searcher = fsys{}

// Grep searches inside the container using rg when installed (cached per
// container), falling back to the staged mochy-helper grep binary. Returns an
// explicit error if neither rg nor mochy-helper is available (never falls back
// silently to POSIX grep).
func (f fsys) Grep(ctx context.Context, q execenv.GrepQuery) (execenv.GrepResult, error) {
	if err := posix.ValidateGrepPattern(q); err != nil {
		return execenv.GrepResult{}, err
	}
	if _, err := f.w.p.container(ctx, f.w.ref); err != nil {
		return execenv.GrepResult{}, err
	}
	root, _, err := f.w.p.probe(ctx, f.w.id)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	s := f.w.p.stateOf(f.w.id)
	return posix.RunGrep("docker", "container", root, q, &s.Search,
		func(args []string) (posix.ExecResult, error) {
			argv := append([]string{"rg"}, args...)
			return f.w.p.execInDir(ctx, f.w.id, root, argv, nil, sandboxhelper.MaxGrepOutput)
		},
		func() (bool, error) {
			return f.w.p.ensureHelper(ctx, f.w.id)
		},
		func(dir string, reqBytes []byte) (posix.ExecResult, error) {
			return f.w.p.execInDir(ctx, f.w.id, dir, []string{sandboxhelper.HelperBinPath, "grep"}, reqBytes, sandboxhelper.MaxGrepJSONRead)
		},
	)
}

// execInDir runs argv inside cid with WorkingDir set and a custom stdout cap.
func (p *Provider) execInDir(ctx context.Context, cid, workDir string, argv []string, in []byte, maxOut int) (posix.ExecResult, error) {
	ctx, cancel := p.withTaskTimeout(ctx)
	defer cancel()
	ex, err := p.cli.ExecCreate(ctx, cid, client.ExecCreateOptions{
		Cmd:          argv,
		WorkingDir:   workDir,
		AttachStdin:  in != nil,
		AttachStdout: true,
		AttachStderr: true,
	})
	if err != nil {
		return posix.ExecResult{}, classify(err)
	}
	att, err := p.cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return posix.ExecResult{}, classify(err)
	}
	var closeOnce sync.Once
	closeConn := func() { closeOnce.Do(att.Close) }
	defer closeConn()
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			closeConn()
		case <-done:
		}
	}()
	writeErr := make(chan error, 1)
	if in != nil {
		go func() {
			_, werr := att.Conn.Write(in)
			if cerr := att.CloseWrite(); werr == nil {
				werr = cerr
			}
			writeErr <- werr
		}()
	} else {
		writeErr <- nil
	}
	out := posix.NewLimitedWriter(maxOut)
	errOut := posix.NewLimitedWriter(64 << 10)
	_, copyErr := stdcopy.StdCopy(out, errOut, att.Reader)
	if err := ctx.Err(); err != nil {
		return posix.ExecResult{}, err
	}
	if copyErr != nil && copyErr != io.EOF {
		return posix.ExecResult{}, fmt.Errorf("docker: read exec output: %w", classify(copyErr))
	}
	if err := <-writeErr; err != nil {
		return posix.ExecResult{}, fmt.Errorf("docker: write exec input: %w", classify(err))
	}
	code, err := p.execExit(ctx, ex.ID)
	if err != nil {
		return posix.ExecResult{}, err
	}
	return posix.ExecResult{Stdout: out.Bytes(), Stderr: errOut.Bytes(), Truncated: out.Truncated(), Code: code}, nil
}
