package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fsearch"
	"github.com/mochyai/mochy/internal/execenv/sandboxhelper"
)

var _ execenv.Searcher = fsys{}

// Grep searches inside the container using rg when installed (cached per
// container), falling back to the staged mochy-helper grep binary. Returns an
// explicit error if neither rg nor mochy-helper is available (never falls back
// silently to POSIX grep).
func (f fsys) Grep(ctx context.Context, q execenv.GrepQuery) (execenv.GrepResult, error) {
	if q.Pattern == "" {
		return execenv.GrepResult{}, errors.New("pattern is required")
	}
	if _, err := f.w.p.container(ctx, f.w.ref); err != nil {
		return execenv.GrepResult{}, err
	}
	root, _, err := f.w.p.probe(ctx, f.w.id)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	fq, err := sandboxhelper.BuildGrepQuery(root, q)
	if err != nil {
		return execenv.GrepResult{}, err
	}

	s := f.w.p.stateOf(f.w.id)
	return s.search.Search(func() ([]byte, []byte, int, bool, error) {

		argv := append([]string{"rg", "--no-messages"}, fsearch.RgArgs(fq)...)
		r, err := f.w.p.execInDir(ctx, f.w.id, root, argv, nil, sandboxhelper.MaxGrepOutput)
		return r.stdout, r.stderr, r.code, r.truncated, err
	}, func() (execenv.GrepResult, error) { return f.grepWithHelper(ctx, fq) })
}

func (f fsys) grepWithHelper(ctx context.Context, fq fsearch.Query) (execenv.GrepResult, error) {
	hasHelper, err := f.w.p.ensureHelper(ctx, f.w.id)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	if !hasHelper {
		return execenv.GrepResult{}, errors.New("docker: neither rg nor mochy-helper is available in container")
	}
	reqBytes, err := json.Marshal(sandboxhelper.GrepRequest{Query: fq, MaxBytes: sandboxhelper.MaxGrepOutput})
	if err != nil {
		return execenv.GrepResult{}, err
	}
	r, err := f.w.p.execInDir(ctx, f.w.id, fq.Dir, []string{sandboxhelper.HelperBinPath, "grep"}, reqBytes, sandboxhelper.MaxGrepJSONRead)
	if err != nil {
		if isExecNotFound(err) {
			return execenv.GrepResult{}, errors.New("docker: neither rg nor mochy-helper is available in container")
		}
		return execenv.GrepResult{}, err
	}
	if r.code == 127 || r.code == 126 {
		return execenv.GrepResult{}, errors.New("docker: neither rg nor mochy-helper is available in container")
	}
	return sandboxhelper.DecodeGrepResponse(r.stdout, r.stderr, r.code)
}

func isExecNotFound(err error) bool {
	return err != nil && sandboxhelper.IsExecNotFoundMsg(err.Error())
}

// execInDir runs argv inside cid with WorkingDir set and a custom stdout cap.
func (p *Provider) execInDir(ctx context.Context, cid, workDir string, argv []string, in []byte, maxOut int) (helperResult, error) {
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
		return helperResult{}, classify(err)
	}
	att, err := p.cli.ExecAttach(ctx, ex.ID, client.ExecAttachOptions{})
	if err != nil {
		return helperResult{}, classify(err)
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
	out := &limitedWriter{max: maxOut}
	errOut := &limitedWriter{max: 64 << 10}
	_, copyErr := stdcopy.StdCopy(out, errOut, att.Reader)
	if err := ctx.Err(); err != nil {
		return helperResult{}, err
	}
	if copyErr != nil && copyErr != io.EOF {
		return helperResult{}, fmt.Errorf("docker: read exec output: %w", classify(copyErr))
	}
	if err := <-writeErr; err != nil {
		return helperResult{}, fmt.Errorf("docker: write exec input: %w", classify(err))
	}
	code, err := p.execExit(ctx, ex.ID)
	if err != nil {
		return helperResult{}, err
	}
	return helperResult{stdout: out.buf.Bytes(), stderr: errOut.buf.Bytes(), truncated: out.truncated, code: code}, nil
}
