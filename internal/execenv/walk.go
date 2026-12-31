package execenv

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// WalkEntryOverhead is the fixed per-entry byte allowance used with
// WalkSpec.MaxBytes so every provider enforces the same listing budget.
const WalkEntryOverhead = 64

// MaxWalkPatterns and MaxWalkPatternBytes bound MatchRegex payloads.
const (
	MaxWalkPatterns     = 64
	MaxWalkPatternBytes = 8 << 10
)

// CompileWalkRegex compiles spec.MatchRegex into Go RE2 matchers. Empty
// patterns returns nil (matches every regular file).
func CompileWalkRegex(patterns []string) ([]*regexp.Regexp, error) {
	if len(patterns) == 0 {
		return nil, nil
	}
	if len(patterns) > MaxWalkPatterns {
		return nil, fmt.Errorf("execenv: too many walk patterns (%d > %d)", len(patterns), MaxWalkPatterns)
	}
	var total int
	out := make([]*regexp.Regexp, 0, len(patterns))
	for _, p := range patterns {
		total += len(p)
		if total > MaxWalkPatternBytes {
			return nil, fmt.Errorf("execenv: walk patterns exceed %d bytes", MaxWalkPatternBytes)
		}
		re, err := regexp.Compile(p)
		if err != nil {
			return nil, fmt.Errorf("execenv: invalid walk pattern %q: %w", p, err)
		}
		out = append(out, re)
	}
	return out, nil
}

// MatchWalkRegex reports whether rel matches res (always true when res is empty).
func MatchWalkRegex(res []*regexp.Regexp, rel string) bool {
	if len(res) == 0 {
		return true
	}
	for _, re := range res {
		if re.MatchString(rel) {
			return true
		}
	}
	return false
}

// WalkEntryBytes is the estimated listing size of one entry with path rel.
func WalkEntryBytes(rel string) int64 {
	return WalkEntryOverhead + int64(len(rel))
}

type localTreeOps struct {
	readDir    func(relDir string) ([]fs.DirEntry, error)
	lstat      func(relPath string) (fs.FileInfo, error)
	open       func(relPath string) (io.ReadCloser, error)
	mapRootErr func(error) error
}

func softEnded(ctx, softCtx context.Context) bool {
	return softCtx != nil && softCtx.Err() != nil && ctx.Err() == nil
}

// WalkHost walks a host OS directory rootDir under spec in deterministic
// name-sorted depth-first order without following symlinks. If softCtx ends
// while ctx is still live, WalkHost stops cleanly and returns the entries
// collected so far with Truncated=true. Pass nil softCtx when no soft
// deadline applies.
func WalkHost(ctx, softCtx context.Context, rootDir string, spec WalkSpec) (WalkResult, error) {
	if err := ctx.Err(); err != nil {
		return WalkResult{}, err
	}
	matchers, err := CompileWalkRegex(spec.MatchRegex)
	if err != nil {
		return WalkResult{}, err
	}
	st, err := os.Stat(rootDir)
	if err != nil {
		return WalkResult{}, err
	}
	if !st.IsDir() {
		return WalkResult{}, fmt.Errorf("execenv: %s is not a directory", rootDir)
	}
	fullPath := func(rel string) string {
		if rel == "" {
			return rootDir
		}
		return filepath.Join(rootDir, filepath.FromSlash(rel))
	}
	ops := localTreeOps{
		readDir: func(relDir string) ([]fs.DirEntry, error) { return os.ReadDir(fullPath(relDir)) },
		lstat:   func(relPath string) (fs.FileInfo, error) { return os.Lstat(fullPath(relPath)) },
		open:    func(relPath string) (io.ReadCloser, error) { return os.Open(fullPath(relPath)) },
	}
	return walkLocalTree(ctx, softCtx, ops, matchers, spec)
}

func walkLocalTree(ctx, softCtx context.Context, ops localTreeOps, matchers []*regexp.Regexp, spec WalkSpec) (WalkResult, error) {
	var canEnterDir func(relDir string) bool
	if !spec.FailOnUnreadable && len(spec.MatchRegex) > 0 {
		canEnterDir = buildWalkDirPruner(spec.MatchRegex)
	}
	var out WalkResult
	var usedBytes int64
	var step func(relPrefix string) error
	step = func(relPrefix string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if softEnded(ctx, softCtx) {
			out.Truncated = true
			return nil
		}
		ents, rerr := ops.readDir(relPrefix)
		if rerr != nil {
			if relPrefix == "" || spec.FailOnUnreadable {
				if ops.mapRootErr != nil {
					return ops.mapRootErr(rerr)
				}
				return rerr
			}
			return nil
		}
		slices.SortFunc(ents, func(a, b fs.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
		for _, e := range ents {
			if out.Truncated {
				return nil
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if softEnded(ctx, softCtx) {
				out.Truncated = true
				return nil
			}
			typ := e.Type()
			if typ&fs.ModeSymlink != 0 {
				continue
			}
			name := e.Name()
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			if typ.IsDir() {
				if canEnterDir == nil || canEnterDir(rel) {
					if err := step(rel); err != nil {
						return err
					}
				}
				continue
			}
			if !typ.IsRegular() {
				// Unknown mode on filesystems without d_type: verify with Lstat.
				if typ != 0 {
					continue
				}
				fi, err := ops.lstat(rel)
				if err != nil || fi.Mode()&fs.ModeSymlink != 0 {
					continue
				}
				if fi.IsDir() {
					if canEnterDir == nil || canEnterDir(rel) {
						if err := step(rel); err != nil {
							return err
						}
					}
					continue
				}
				if !fi.Mode().IsRegular() {
					continue
				}
			}
			if !MatchWalkRegex(matchers, rel) {
				continue
			}
			if spec.MaxMatches > 0 && len(out.Entries) >= spec.MaxMatches {
				out.Truncated = true
				return nil
			}
			eb := WalkEntryBytes(rel)
			if spec.MaxBytes > 0 && usedBytes+eb > spec.MaxBytes {
				out.Truncated = true
				return nil
			}
			fi, err := e.Info()
			if err != nil || fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular() {
				continue
			}
			entry := WalkEntry{Rel: rel, Size: fi.Size(), ModTime: fi.ModTime()}
			if spec.HashUpTo > 0 && fi.Size() <= spec.HashUpTo {
				sum, softStop, herr := hashLocalStream(ctx, softCtx, ops, rel, spec.HashUpTo)
				if herr != nil {
					return herr
				}
				if softStop {
					out.Truncated = true
					return nil
				}
				entry.SHA256 = sum
			}
			usedBytes += eb
			out.Entries = append(out.Entries, entry)
		}
		return nil
	}
	if err := step(""); err != nil {
		return WalkResult{}, err
	}
	return out, nil
}

func hashLocalStream(ctx, softCtx context.Context, ops localTreeOps, rel string, maxBytes int64) (sum []byte, softStop bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if softEnded(ctx, softCtx) {
		return nil, true, nil
	}
	f, oerr := ops.open(rel)
	if oerr != nil {
		return nil, false, nil
	}
	defer f.Close()
	if statter, ok := f.(interface{ Stat() (fs.FileInfo, error) }); ok {
		fi, serr := statter.Stat()
		if serr != nil || !fi.Mode().IsRegular() || fi.Size() > maxBytes {
			return nil, false, nil
		}
	}
	h := sha256.New()
	var buf [32 << 10]byte
	var total int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if softEnded(ctx, softCtx) {
			return nil, true, nil
		}
		n, rerr := f.Read(buf[:])
		if n > 0 {
			if int64(n) > maxBytes-total {
				return nil, false, nil
			}
			total += int64(n)
			if _, werr := h.Write(buf[:n]); werr != nil {
				return nil, false, nil
			}
		}
		if rerr == io.EOF {
			return h.Sum(nil), false, nil
		}
		if rerr != nil {
			return nil, false, nil
		}
	}
}
