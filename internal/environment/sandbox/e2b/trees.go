package e2b

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

var (
	_ execenv.TreeArchiver  = fsys{}
	_ execenv.TreeExtractor = fsys{}
)

// Archive streams t as a tar archive rooted at t's base name.
func (f fsys) Archive(ctx context.Context, t execenv.Target) (io.ReadCloser, error) {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return nil, err
	}
	if _, err := f.w.p.envdStat(ctx, conn, t.Path); err != nil {
		return nil, err
	}
	parent := path.Dir(t.Path)
	base := path.Base(t.Path)
	if t.Path == "/" {
		parent, base = "/", "."
	}
	stream, err := f.w.p.envdOpenStream(ctx, conn, "/process.Process/Start", envdStartReq{
		Process: envdProcessConfig{
			Cmd:  "tar",
			Args: []string{"-cf", "-", "-C", parent, base},
		},
	})
	if err != nil {
		return nil, err
	}
	pr, pw := io.Pipe()
	go func() {
		defer stream.Close()
		defer func() {
			if r := recover(); r != nil {
				pw.CloseWithError(fmt.Errorf("e2b: archive panic: %v", r))
			}
		}()
		errBuf := posix.NewLimitedWriter(4 << 10)
		for {
			ev, err := stream.Next()
			if errors.Is(err, io.EOF) {
				pw.Close()
				return
			}
			if err != nil {
				pw.CloseWithError(err)
				return
			}
			if ev.Data != nil {
				if ev.Data.Stdout != "" {
					raw, derr := base64.StdEncoding.DecodeString(ev.Data.Stdout)
					if derr != nil {
						pw.CloseWithError(derr)
						return
					}
					if _, werr := pw.Write(raw); werr != nil {
						return
					}
				}
				if ev.Data.Stderr != "" {
					if raw, derr := base64.StdEncoding.DecodeString(ev.Data.Stderr); derr == nil {
						_, _ = errBuf.Write(raw) // LimitedWriter never returns an error
					}
				}
			}
			if ev.End != nil && ev.End.ExitCode != 0 {
				pw.CloseWithError(fmt.Errorf("e2b: archive %s: tar exit %d: %s", t.DisplayPath, ev.End.ExitCode, strings.TrimSpace(errBuf.String())))
				return
			}
		}
	}()
	return pr, nil
}

// Extract creates t and unpacks the tar stream r into it.
func (f fsys) Extract(ctx context.Context, t execenv.Target, r io.Reader) error {
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return err
	}
	tmpTar := recBase + "/extract-" + randomHex(8) + ".tar"
	if _, err := f.w.p.sh(ctx, conn, `mkdir -p -- "$1" "$2"`, nil, recBase, t.Path); err != nil {
		return err
	}
	if err := f.w.p.envdWriteFile(ctx, conn, tmpTar, r); err != nil {
		return err
	}
	res, err := f.w.p.sh(ctx, conn, `tar -xf "$1" -C "$2"; rc=$?; rm -f -- "$1"; exit $rc`, nil, tmpTar, t.Path)
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("e2b: extract %s: %s", t.DisplayPath, bytes.TrimSpace(res.Stderr))
	}
	return nil
}

// Walk lists regular files below t in deterministic name-sorted depth-first
// order without following symlinks, filtering by spec.MatchRegex and enforcing
// spec.MaxMatches / spec.MaxBytes. When spec.HashUpTo > 0, matched entries at
// or below HashUpTo are hashed in a second pass.
func (f fsys) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	matchers, err := execenv.CompileWalkRegex(spec.MatchRegex)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	maxBytes := spec.MaxBytes
	if maxBytes <= 0 {
		maxBytes = int64(f.w.p.cfg.MaxOutputBytes)
	}
	strictArg := ""
	if spec.FailOnUnreadable {
		strictArg = "1"
	}
	res, err := f.w.p.sh(ctx, conn, posix.WalkStatScript, nil, t.Path, strictArg)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	switch res.Code {
	case 0:
	case 3:
		return execenv.WalkResult{}, fmt.Errorf("e2b: %s: %w", t.DisplayPath, fs.ErrNotExist)
	case 4:
		return execenv.WalkResult{}, fmt.Errorf("e2b: %s is not a directory", t.DisplayPath)
	default:
		return execenv.WalkResult{}, fmt.Errorf("e2b: walk %s: %s", t.DisplayPath, bytes.TrimSpace(res.Stderr))
	}

	wc := posix.NewWalkCollector(matchers, spec.MaxMatches, maxBytes)
	budgetTruncated := false
	if _, werr := wc.Write(res.Stdout); werr != nil {
		if !errors.Is(werr, posix.ErrStopStream) {
			return execenv.WalkResult{}, werr
		}
		budgetTruncated = true
	}
	out := wc.Finish(res.Truncated || budgetTruncated)
	if spec.HashUpTo > 0 && len(out.Entries) > 0 {
		hashTrunc, herr := f.hashMatched(ctx, conn, t.Path, out.Entries, spec.HashUpTo)
		if herr != nil {
			return execenv.WalkResult{}, herr
		}
		if hashTrunc {
			out.Truncated = true
		}
	}
	return out, nil
}

func (f fsys) hashMatched(ctx context.Context, conn sandboxConn, dir string, entries []execenv.WalkEntry, hashUpTo int64) (bool, error) {
	stdin := posix.BuildHashStdin(entries, hashUpTo)
	if len(stdin) == 0 {
		return false, nil
	}
	res, err := f.w.p.sh(ctx, conn, posix.WalkHashScript, stdin, dir)
	if err != nil {
		return false, err
	}
	if res.Code != 0 {
		return false, fmt.Errorf("e2b: hash %s: exit %d: %s", dir, res.Code, bytes.TrimSpace(res.Stderr))
	}
	hc := posix.NewHashCollector(entries)
	truncated := res.Truncated
	if _, werr := hc.Write(res.Stdout); werr != nil {
		if errors.Is(werr, posix.ErrStopStream) {
			truncated = true
		} else {
			return false, werr
		}
	}
	return truncated, nil
}
