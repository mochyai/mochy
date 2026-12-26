package posix

import (
	"encoding/json"
	"errors"
	"fmt"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fsearch"
)

// RunGrep executes a structured search using rg (cached via cache), falling
// back to staged mochy-helper grep when rg is unavailable. Returns an explicit
// error if neither rg nor mochy-helper is available.
func RunGrep(
	provider, worldKind, root string,
	q execenv.GrepQuery,
	cache *sandboxhelper.SearchCache,
	runRg func(args []string) (ExecResult, error),
	ensureHelper func() (bool, error),
	runHelper func(dir string, reqBytes []byte) (ExecResult, error),
) (execenv.GrepResult, error) {
	fq, err := sandboxhelper.BuildGrepQuery(root, q)
	if err != nil {
		return execenv.GrepResult{}, err
	}
	unavailableErr := func() error {
		return fmt.Errorf("%s: neither rg nor mochy-helper is available in %s", provider, worldKind)
	}
	return cache.Search(func() ([]byte, []byte, int, bool, error) {
		args := append([]string{"--no-messages"}, fsearch.RgArgs(fq)...)
		r, err := runRg(args)
		return r.Stdout, r.Stderr, r.Code, r.Truncated, err
	}, func() (execenv.GrepResult, error) {
		hasHelper, err := ensureHelper()
		if err != nil {
			return execenv.GrepResult{}, err
		}
		if !hasHelper {
			return execenv.GrepResult{}, unavailableErr()
		}
		reqBytes, err := json.Marshal(sandboxhelper.GrepRequest{Query: fq, MaxBytes: sandboxhelper.MaxGrepOutput})
		if err != nil {
			return execenv.GrepResult{}, err
		}
		r, err := runHelper(fq.Dir, reqBytes)
		if err != nil {
			if sandboxhelper.IsExecNotFoundMsg(err.Error()) {
				return execenv.GrepResult{}, unavailableErr()
			}
			return execenv.GrepResult{}, err
		}
		if r.Code == 127 || r.Code == 126 {
			return execenv.GrepResult{}, unavailableErr()
		}
		return sandboxhelper.DecodeGrepResponse(r.Stdout, r.Stderr, r.Code)
	})
}

// ValidateGrepPattern rejects an empty pattern before any provider RPC.
func ValidateGrepPattern(q execenv.GrepQuery) error {
	if q.Pattern == "" {
		return errors.New("pattern is required")
	}
	return nil
}
