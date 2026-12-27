//go:build darwin || linux || windows

package hostexec

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mochyai/mochy/internal/execenv/fsearch"
)

// OpFSGrep searches file contents on this host, never through a shell: rg
// when it is on the user's PATH, else fsearch's native search, which prints
// as rg does (910e189 cmd/mochy/ops.go:124-133). It needs FS.
const OpFSGrep = "fs.grep"

// CodeSearch refuses a search that cannot run as asked: a bad pattern,
// glob or type, a missing path, or rg failing. Msg is the reason alone.
const CodeSearch = "search"

// maxGrepOutput bounds the output of one search, cut at a line.
const maxGrepOutput = 2 << 20

// GrepReq is one search. Path is resolved as every fs op resolves it and
// printed cleaned and slash-separated, whether rg or the native search
// runs: "", "." and "./" print bare names, "./b" and "b/" print "b/...".
// Globs are rg --glob overrides; Before, After and LineNumbers apply to
// content mode.
type GrepReq struct {
	World       World    `json:"world"`
	Path        string   `json:"path"`
	Pattern     string   `json:"pattern"`
	Globs       []string `json:"globs,omitempty"`
	Type        string   `json:"type,omitempty"`
	Mode        string   `json:"mode"`
	IgnoreCase  bool     `json:"ignore_case,omitempty"`
	Multiline   bool     `json:"multiline,omitempty"`
	LineNumbers bool     `json:"line_numbers,omitempty"`
	Before      int      `json:"before,omitempty"`
	After       int      `json:"after,omitempty"`
}

// GrepRes is the output as rg prints it; Truncated: it was cut at a line.
type GrepRes struct {
	Output    []byte `json:"output,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

func (e *Executor) grep(ctx context.Context, r GrepReq) (GrepRes, error) {
	root, full, err := e.target(r.World, r.Path)
	if err != nil {
		return GrepRes{}, err
	}
	defer e.managedRoot.RLockIfOverlapping(full)()
	switch fsearch.Mode(r.Mode) {
	case fsearch.ModeContent, fsearch.ModeFiles, fsearch.ModeCount:
	default:
		return GrepRes{}, refuse(CodeInvalid, "grep mode %q", r.Mode)
	}
	// rg prints the path it is given verbatim ("./b", "b/"), the native
	// search joins it cleanly: only a clean path prints the same in both.
	display := filepath.ToSlash(filepath.Clean(r.Path))
	q := fsearch.Query{Pattern: r.Pattern, Root: full, Display: display, Dir: root, Globs: r.Globs, Type: r.Type,
		Mode: fsearch.Mode(r.Mode), IgnoreCase: r.IgnoreCase, Multiline: r.Multiline, LineNumbers: r.LineNumbers,
		Before: r.Before, After: r.After}
	env := commandEnv(e.env, nil)
	var res fsearch.Result
	if rg, lerr := lookPath("rg", env, root); lerr == nil {
		res, err = grepRg(ctx, rg, root, env, q)
	} else {
		res, err = fsearch.Grep(ctx, q, maxGrepOutput)
	}
	if ctx.Err() != nil {
		return GrepRes{}, ctx.Err()
	}
	var re *Error
	if errors.As(err, &re) {
		return GrepRes{}, err
	}
	if err != nil {
		return GrepRes{}, refuse(CodeSearch, "%v", err)
	}
	return GrepRes{Output: []byte(res.Output), Truncated: res.Truncated}, nil
}

// grepRg runs rg from the world root, its output and its errors apart. Exit
// 1 is no match; exit 2 with output means some files could not be read and
// the matches found still count. Anything else is the search's failure.
func grepRg(ctx context.Context, rg, root string, env []string, q fsearch.Query) (fsearch.Result, error) {
	stdout, stderr := cappedBuffer{max: maxGrepOutput}, cappedBuffer{max: 64 << 10}
	cmd := exec.Command(rg, fsearch.RgArgs(q)...)
	cmd.Dir, cmd.Env = root, env
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := runBound(ctx, cmd); err != nil {
		return fsearch.Result{}, err
	}
	switch x := exitOf(cmd.ProcessState); {
	case x.Signal == "" && (x.Code == 0 || x.Code == 1):
	case x.Code == 2 && stdout.buf.Len() > 0:
	default:
		msg := strings.TrimSpace(string(stderr.output()))
		switch {
		case msg != "":
		case x.Signal != "":
			msg = "rg was killed by SIG" + x.Signal
		default:
			msg = fmt.Sprintf("rg exited with code %d", x.Code)
		}
		return fsearch.Result{}, errors.New(msg)
	}
	out := stdout.buf.Bytes()
	if stdout.cut {
		out = out[:strings.LastIndexByte(string(out), '\n')+1]
	}
	return fsearch.Result{Output: string(out), Truncated: stdout.cut}, nil
}
