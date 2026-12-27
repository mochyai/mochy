package docker

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

var (
	_ execenv.TreeArchiver  = fsys{}
	_ execenv.TreeExtractor = fsys{}
)

// Archive is the daemon's archive of t, rooted at t's base name.
func (f fsys) Archive(ctx context.Context, t execenv.Target) (io.ReadCloser, error) {
	res, err := f.w.p.cli.CopyFromContainer(ctx, f.w.id, client.CopyFromContainerOptions{SourcePath: t.Path})
	if err != nil {
		return nil, f.notExist(ctx, t.Path, err)
	}
	return res.Content, nil
}

// Extract makes t and hands the archive to the daemon, which unpacks it
// there.
func (f fsys) Extract(ctx context.Context, t execenv.Target, r io.Reader) error {
	res, err := f.w.p.sh(ctx, f.w.id, mkdirScript, nil, t.Path)
	if err != nil {
		return err
	}
	if res.Code != 0 {
		return fmt.Errorf("docker: create %s: %s", t.DisplayPath, bytes.TrimSpace(res.Stderr))
	}
	if _, err := f.w.p.cli.CopyToContainer(ctx, f.w.id, client.CopyToContainerOptions{DestinationPath: t.Path, Content: r}); err != nil {
		return fmt.Errorf("docker: copy into %s: %w", t.DisplayPath, classify(err))
	}
	return nil
}

// Walk lists regular files below t by streaming NUL-terminated stat records
// out of the container, filtering by spec.MatchRegex on the fly so unmatched
// files (such as node_modules) never consume the output budget, and stopping
// early on spec.MaxMatches / spec.MaxBytes. When spec.HashUpTo > 0, only the
// matched entries at or below HashUpTo are hashed in a second streaming call.
func (f fsys) Walk(ctx context.Context, t execenv.Target, spec execenv.WalkSpec) (execenv.WalkResult, error) {
	matchers, err := execenv.CompileWalkRegex(spec.MatchRegex)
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
	w := posix.NewWalkCollector(matchers, spec.MaxMatches, maxBytes)
	stderr, code, truncated, err := f.w.p.shStream(ctx, f.w.id, posix.WalkStatScript, posix.WalkTimeout, nil, w, t.Path, strictArg)
	if err != nil {
		return execenv.WalkResult{}, err
	}
	switch code {
	case 0:
	case 3:
		return execenv.WalkResult{}, fmt.Errorf("docker: %s: %w", t.DisplayPath, fs.ErrNotExist)
	case 4:
		return execenv.WalkResult{}, fmt.Errorf("docker: %s is not a directory", t.DisplayPath)
	default:
		return execenv.WalkResult{}, fmt.Errorf("docker: list %s: %s", t.DisplayPath, bytes.TrimSpace(stderr))
	}
	out := w.Finish(truncated)
	if spec.HashUpTo > 0 && len(out.Entries) > 0 {
		hashTrunc, herr := f.hashMatched(ctx, t.Path, out.Entries, spec.HashUpTo)
		if herr != nil {
			return execenv.WalkResult{}, herr
		}
		if hashTrunc {
			out.Truncated = true
		}
	}
	return out, nil
}

func (f fsys) hashMatched(ctx context.Context, dir string, entries []execenv.WalkEntry, hashUpTo int64) (bool, error) {
	stdin := posix.BuildHashStdin(entries, hashUpTo)
	if len(stdin) == 0 {
		return false, nil
	}
	hw := posix.NewHashCollector(entries)
	stderr, code, truncated, err := f.w.p.shStream(ctx, f.w.id, posix.WalkHashScript, posix.WalkTimeout, stdin, hw, dir)
	if err != nil {
		return false, err
	}
	if code != 0 {
		return false, fmt.Errorf("docker: hash %s: exit %d: %s", dir, code, bytes.TrimSpace(stderr))
	}
	return truncated, nil
}

// mkdirScript $1=dir creates dir and its parents.
const mkdirScript = `mkdir -p -- "$1"`
