package e2b

import (
	"context"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

var _ execenv.Searcher = fsys{}

// Grep searches files inside the E2B microVM via rg (cached per sandbox),
// falling back to staged mochy-helper grep. Returns an explicit error if
// neither rg nor mochy-helper is available.
func (f fsys) Grep(ctx context.Context, q execenv.GrepQuery) (execenv.GrepResult, error) {
	if err := posix.ValidateGrepPattern(q); err != nil {
		return execenv.GrepResult{}, err
	}
	conn, err := f.w.p.connFor(ctx, f.w.id)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	root, _, err := f.w.p.probe(ctx, conn)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	s := f.w.p.stateOf(f.w.id)
	return posix.RunGrep("e2b", "sandbox", root, q, &s.Search,
		func(args []string) (posix.ExecResult, error) {
			return f.w.p.execRun(ctx, conn, root, "rg", args, nil, sandboxhelper.MaxGrepOutput)
		},
		func() (bool, error) {
			return f.w.p.ensureHelper(ctx, conn)
		},
		func(dir string, reqBytes []byte) (posix.ExecResult, error) {
			return f.w.p.execRun(ctx, conn, dir, sandboxhelper.HelperBinPath, []string{"grep"}, reqBytes, sandboxhelper.MaxGrepJSONRead)
		},
	)
}
