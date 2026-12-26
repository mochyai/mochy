package helper

import (
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"github.com/mochyai/mochy/internal/execenv"
)

// SearchCache remembers a missing rg for the lifetime of one sandbox.
// A transient execution failure must not disable rg.
type SearchCache struct{ missing atomic.Bool }

func (c *SearchCache) Search(run func() (stdout, stderr []byte, code int, truncated bool, err error), fallback func() (execenv.GrepResult, error)) (execenv.GrepResult, error) {
	if !c.missing.Load() {
		out, stderr, code, truncated, err := run()
		switch {
		case err != nil && !IsExecNotFoundMsg(err.Error()):
			return execenv.GrepResult{}, err
		case err != nil || code == 127 || (code == 126 && IsExecNotFoundMsg(string(stderr))):
			c.missing.Store(true)
		case code == 0 || code == 1 || code == 2 && len(out) > 0:
			return TrimGrepOutput(out, truncated), nil
		default:
			if msg := strings.TrimSpace(string(stderr)); msg != "" {
				return execenv.GrepResult{}, errors.New(msg)
			}
			return execenv.GrepResult{}, fmt.Errorf("rg exited with code %d", code)
		}
	}
	return fallback()
}
