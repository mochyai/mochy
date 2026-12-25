// Package fsearch searches file contents natively, as rg does, without
// depending on rg, grep or a shell being installed, nor on their flavor
// (GNU, BSD, busybox, PowerShell, cmd). Providers run rg when available
// and this search otherwise. It imports only the standard library.
package fsearch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// Mode is what a search prints: matching lines, the names of matching
// files, or a count per file.
type Mode string

const (
	ModeContent Mode = "content"
	ModeFiles   Mode = "files_with_matches"
	ModeCount   Mode = "count"
)

// Query is one search. Root is the OS path searched; Display is the same
// path relative to rg's working directory, clean and slash-separated ("."
// for the directory itself), and every printed path starts with it, "."
// giving bare names. Dir is that working directory. Globs are rg --glob
// overrides, anchored at Dir as rg anchors them when Root is inside it;
// Before and After are context lines and LineNumbers numbers them, in
// content mode only.
type Query struct {
	Pattern     string   `json:"pattern"`
	Root        string   `json:"root"`
	Display     string   `json:"display"`
	Dir         string   `json:"dir"`
	Globs       []string `json:"globs,omitempty"`
	Type        string   `json:"type,omitempty"`
	Mode        Mode     `json:"mode"`
	IgnoreCase  bool     `json:"ignore_case,omitempty"`
	Multiline   bool     `json:"multiline,omitempty"`
	LineNumbers bool     `json:"line_numbers,omitempty"`
	Before      int      `json:"before,omitempty"`
	After       int      `json:"after,omitempty"`
}

// Result is the output as rg prints it, cut at a line once it would pass
// the byte budget; Truncated reports the cut.
type Result struct {
	Output    string `json:"output,omitempty"`
	Truncated bool   `json:"truncated,omitempty"`
}

// RgArgs renders q as rg arguments searching q.Display from rg's working
// directory, the single definition of what each query field means. Paths
// print with forward slashes, as on any host.
func RgArgs(q Query) []string {
	args := []string{"--no-config", "--hidden", "--engine", "auto", "--path-separator", "/"}
	for _, g := range q.Globs {
		args = append(args, "--glob", g)
	}
	if q.Multiline {
		args = append(args, "-U", "--multiline-dotall")
	}
	if q.IgnoreCase {
		args = append(args, "-i")
	}
	switch q.Mode {
	case ModeFiles:
		args = append(args, "-l")
	case ModeCount:
		// Keep path:count even for a single file.
		args = append(args, "-c", "--with-filename")
	}
	if q.LineNumbers {
		args = append(args, "-n")
	}
	if q.Before > 0 {
		args = append(args, "-B", strconv.Itoa(q.Before))
	}
	if q.After > 0 {
		args = append(args, "-A", strconv.Itoa(q.After))
	}
	if strings.HasPrefix(q.Pattern, "-") {
		args = append(args, "-e", q.Pattern)
	} else {
		args = append(args, q.Pattern)
	}
	if q.Type != "" {
		args = append(args, "--type", q.Type)
	}
	if q.Display == "." {
		// Given ".", rg prints "./a.go"; given no path it searches its
		// working directory and prints "a.go", as display does. It reads
		// stdin instead only when stdin is a file or pipe; exec's nil
		// Stdin is the null device.
		return args
	}
	return append(args, "--", q.Display)
}

// display is the printed path of a file found under the root: Display
// joined with its path relative to Root, as rg prints it.
func (q Query) display(p string) string {
	rel, err := filepath.Rel(q.Root, p)
	if err != nil || rel == "." {
		return q.Display
	}
	return path.Join(q.Display, filepath.ToSlash(rel))
}

// globBase is where the globs are anchored: rg matches them against a
// path relative to its working directory when the path is inside it, so
// "deep/**/*.ts" picks the same files whether "." or "deep/a" is searched.
func (q Query) globBase() string {
	if rel, err := filepath.Rel(q.Dir, q.Root); err == nil && filepath.IsLocal(rel) {
		return q.Dir
	}
	return q.Root
}

// statRoot stats the root, naming it as the query did.
func statRoot(q Query) (fs.FileInfo, error) {
	info, err := os.Stat(q.Root)
	if err != nil {
		var pe *fs.PathError
		if errors.As(err, &pe) {
			err = pe.Err
		}
		return nil, fmt.Errorf("%s: %w", q.Display, err)
	}
	return info, nil
}

// ctxReader stops a long read once ctx is done.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (r ctxReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

var errStop = errors.New("stop")
