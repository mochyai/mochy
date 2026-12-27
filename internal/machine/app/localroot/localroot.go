//go:build darwin || linux || windows

// Package localroot owns a single lazily opened host directory via os.Root,
// serializing managed writes, permit-fenced hostexec mutations, and reset
// victim sweeps under one RWMutex without calling execenv.WalkHost.
package localroot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/toolrt"
)

var (
	// ErrConflict indicates a create-only target already exists or an expected
	// token/node/epoch/slot precondition did not hold.
	ErrConflict = errors.New("localroot: conflict")
	// ErrResetBusy indicates a reset sweep is currently active for the scope.
	ErrResetBusy = errors.New("localroot: reset in progress")
	// ErrInvalidPath indicates a path violated relative os.Root containment.
	ErrInvalidPath = errors.New("localroot: invalid path")
	// ErrPermitDenied indicates a hostexec mutation lacked a live matching permit.
	ErrPermitDenied = errors.New("localroot: write permit denied")
	// ErrLockedElsewhere indicates another process holds the external dir lockfile.
	ErrLockedElsewhere = errors.New("localroot: directory locked by another process")
)

// FileMeta describes a regular file enumerated or inspected through os.Root.
type FileMeta struct {
	RelPath string
	Size    int64
	Token   string // full-file lowercase hex SHA-256
	NodeID  string // stable across in-place overwrites (dev:ino / vol:idx)
	FileID  string // includes ctime+size on Unix, creation+write+size on Windows
}

// FenceCheck identifies the owner/scope generation and optional active
// maintenance slot that must hold before mutating disk under Root's lock.
type FenceCheck struct {
	Owner         kernel.OwnerID
	ScopeID       string
	RootDir       string
	ExpectedEpoch int64
	RunID         kernel.RunID
	Gardener      bool
	// AllowActiveSweep permits reset-victim reconciliation when an active
	// sweep matches ExpectedEpoch.
	AllowActiveSweep bool
}

// FenceGate is a read-only consumer registration point checked while Root's
// mutex is held (strictly maintaining Root.mu -> SQLite read lock order).
// Implementations must never re-enter Root.
type FenceGate interface {
	Check(ctx context.Context, req FenceCheck) error
}

// StagedTemp is an fsynced sibling temporary file inside os.Root awaiting
// atomic link/rename publication.
type StagedTemp struct {
	TempRel      string
	TargetToken  string
	TargetNodeID string
	TargetBytes  int64
	CreatedRoot  bool
	CreatedDirs  []string
	dir          *Root
	closed       bool
}

// Root guards one canonical host directory with lazy os.Root opening, an
// external cross-process lockfile keyed by canonical directory path inside a
// caller-supplied lockDir, a single RWMutex, a read-only FenceGate, and
// one-time CallID->PermitID write capabilities.
type Root struct {
	dir      string
	lockPath string
	gate     FenceGate

	mu            sync.RWMutex
	root          *os.Root
	rootInfo      fs.FileInfo
	lockFile      *os.File
	nextPermit    uint64
	permits       map[PermitID]*Permit
	callBinds     map[string]PermitID
	afterSyncHook func(rel string)
}

// SetAfterSyncHook installs an optional hook invoked under Root's exclusive
// lock after a temporary file is fsynced and immediately before the final
// fence check and atomic rename/remove (intended for deterministic race tests).
func (r *Root) SetAfterSyncHook(fn func(rel string)) {
	r.mu.Lock()
	r.afterSyncHook = fn
	r.mu.Unlock()
}

// Open constructs a lazy Root handle guarded by gate. When lockDir is
// non-empty, it must live outside rootDir and the lockfile name is derived
// from the canonicalized rootDir (symlinks resolved, case-folded on
// case-insensitive OSes) so distinct state dirs targeting the same physical
// directory contend on one lock. Open never creates rootDir or lockDir.
func Open(rootDir, lockDir string, gate FenceGate) (*Root, error) {
	if strings.TrimSpace(rootDir) == "" {
		return nil, errors.New("localroot: directory is required")
	}
	abs, err := filepath.Abs(rootDir)
	if err != nil {
		return nil, err
	}
	abs = filepath.Clean(abs)
	var lockPath string
	if strings.TrimSpace(lockDir) != "" {
		absLockDir, err := filepath.Abs(lockDir)
		if err != nil {
			return nil, err
		}
		absLockDir = filepath.Clean(absLockDir)
		if rel, err := filepath.Rel(abs, absLockDir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return nil, fmt.Errorf("localroot: lock directory %q must live outside %q", absLockDir, abs)
		}
		key := canonicalLockKey(abs)
		sum := sha256.Sum256([]byte(key))
		lockPath = filepath.Join(absLockDir, hex.EncodeToString(sum[:])+".lock")
	}
	return &Root{
		dir:       abs,
		lockPath:  lockPath,
		gate:      gate,
		permits:   map[PermitID]*Permit{},
		callBinds: map[string]PermitID{},
	}, nil
}

// canonicalLockKey resolves symlinks on the deepest existing ancestor of dir
// and folds case on case-insensitive OSes so aliases share one lockfile.
func canonicalLockKey(absDir string) string {
	canon := evalSymlinksBestEffort(absDir)
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(canon)
	}
	return canon
}

// Dir returns the cleaned absolute path of the managed directory.
func (r *Root) Dir() string {
	if r == nil {
		return ""
	}
	return r.dir
}

// CanonicalDir returns the canonical identity string for the managed directory
// (symlinks resolved on the deepest existing ancestor, case-folded on
// case-insensitive OSes).
func (r *Root) CanonicalDir() string {
	if r == nil {
		return ""
	}
	return canonicalLockKey(r.dir)
}

// LockPath returns the derived external lockfile path, if configured.
func (r *Root) LockPath() string {
	if r == nil {
		return ""
	}
	return r.lockPath
}

// Close releases any opened os.Root handle and external lockfile.
func (r *Root) Close() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var errs []error
	if r.root != nil {
		if err := r.root.Close(); err != nil {
			errs = append(errs, err)
		}
		r.root, r.rootInfo = nil, nil
	}
	if r.lockFile != nil {
		if err := unlockAndCloseFile(r.lockFile); err != nil {
			errs = append(errs, err)
		}
		r.lockFile = nil
	}
	return errors.Join(errs...)
}

// ScopedPath validates a slash-separated relative path inside the managed root.
// It rejects absolute paths, backslashes, NUL bytes, "."/"..", and dot-prefixed
// hidden segments.
func ScopedPath(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) || strings.ContainsRune(p, '\\') || strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("%w: %q", ErrInvalidPath, p)
	}
	parts := strings.Split(p, "/")
	for _, seg := range parts {
		if seg == "" || seg == "." || seg == ".." {
			return "", fmt.Errorf("%w: %q", ErrInvalidPath, p)
		}
		if strings.HasPrefix(seg, ".") {
			return "", fs.ErrNotExist
		}
	}
	return path.Join(parts...), nil
}

// MatchesHostPath reports whether fullPath overlaps r.Dir() bidirectionally
// (fullPath inside r.Dir(), equal to r.Dir(), or an ancestor directory of
// r.Dir()). When fullPath lies strictly inside r.Dir(), rel is its
// slash-separated relative path and inside is true.
func (r *Root) MatchesHostPath(fullPath string) (rel string, inside bool, overlaps bool) {
	if r == nil || fullPath == "" {
		return "", false, false
	}
	abs, err := filepath.Abs(fullPath)
	if err != nil {
		return "", false, false
	}
	canonTarget := evalSymlinksBestEffort(abs)
	canonRoot := evalSymlinksBestEffort(r.dir)

	if tInfo, tErr := os.Lstat(canonTarget); tErr == nil {
		if rInfo, rErr := os.Lstat(canonRoot); rErr == nil && os.SameFile(tInfo, rInfo) {
			return "", false, true
		}
	}
	if sub, ok := toolrt.RelUnderRoot(toolrt.PathSpaceWorld, filepath.ToSlash(canonTarget), filepath.ToSlash(canonRoot), true); ok {
		if sub == "" {
			return "", false, true
		}
		return sub, true, true
	}
	if _, ok := toolrt.RelUnderRoot(toolrt.PathSpaceWorld, filepath.ToSlash(canonRoot), filepath.ToSlash(canonTarget), true); ok {
		return "", false, true
	}
	return "", false, false
}

// evalSymlinksBestEffort resolves symlinks for the deepest existing ancestor of
// p and reattaches any non-existent trailing segments.
func evalSymlinksBestEffort(p string) string {
	clean := filepath.Clean(p)
	var tail []string
	cur := clean
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			for i := len(tail) - 1; i >= 0; i-- {
				resolved = filepath.Join(resolved, tail[i])
			}
			return resolved
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return clean
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

// ExclusiveHandle exposes Root operations while r.mu is held exclusively.
// Callers may open SQLite transactions inside WithExclusive (forward lock
// order: Root.mu -> SQLite InTx).
type ExclusiveHandle struct {
	r *Root
}

// RLockIfOverlapping acquires r.mu.RLock() once if r is non-nil and any path
// in hostPaths overlaps the managed root, returning an unlock function.
func (r *Root) RLockIfOverlapping(hostPaths ...string) func() {
	if r == nil {
		return func() {}
	}
	for _, p := range hostPaths {
		if _, _, overlaps := r.MatchesHostPath(p); overlaps {
			r.mu.RLock()
			return r.mu.RUnlock
		}
	}
	return func() {}
}

// WithExclusive holds r.mu for writing for the duration of fn.
func (r *Root) WithExclusive(fn func(h ExclusiveHandle) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	return fn(ExclusiveHandle{r: r})
}

// CheckFence verifies fence via r.gate while h holds Root's exclusive lock.
func (h ExclusiveHandle) CheckFence(ctx context.Context, fence FenceCheck) error {
	return h.r.checkFenceLocked(ctx, fence)
}

// ReadView returns a lock-free ReadView over the managed root while h holds
// Root's exclusive lock, never creating the directory if absent.
func (h ExclusiveHandle) ReadView() ReadView {
	rt, ok, _, err := h.r.ensureOpenLocked(false, false)
	if err != nil || !ok {
		return ReadView{}
	}
	return ReadView{rt: rt}
}

// ReadView provides lock-free reads against an already-locked *os.Root inside
// ReadWithFence so callbacks never re-enter Root's RWMutex.
type ReadView struct {
	rt *os.Root
}

// List enumerates all regular non-hidden files in the read view without
// re-acquiring Root's lock.
func (rv ReadView) List() (map[string]FileMeta, error) {
	if rv.rt == nil {
		return map[string]FileMeta{}, nil
	}
	return listInRoot(rv.rt)
}

// Read returns the bytes and FileMeta of relPath in the read view without
// re-acquiring Root's lock.
func (rv ReadView) Read(relPath string) ([]byte, FileMeta, error) {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return nil, FileMeta{}, err
	}
	if rv.rt == nil {
		return nil, FileMeta{}, fs.ErrNotExist
	}
	return readRegularInRoot(rv.rt, rel)
}

// ReadWithFence runs fn under a single r.mu.RLock() after verifying fence via
// r.gate, passing a lock-free ReadView backed by one read-only *os.Root handle.
func (r *Root) ReadWithFence(ctx context.Context, fence FenceCheck, fn func(ctx context.Context, rv ReadView) error) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if err := r.checkFenceLocked(ctx, fence); err != nil {
		return err
	}
	rt, temp, err := r.openReadOnlyTemp()
	if err != nil {
		return err
	}
	if temp && rt != nil {
		defer rt.Close()
	}
	return fn(ctx, ReadView{rt: rt})
}

// ensureOpenLocked verifies any cached os.Root still refers to the live
// directory on disk, lazily creates dir when createDir is true (returning
// createdRoot=true when dir itself did not exist before), and acquires
// the external lockfile whenever acquireLock is true (even when r.root was
// previously cached by a read-only call). Caller must hold r.mu exclusively.
func (r *Root) ensureOpenLocked(createDir, acquireLock bool) (*os.Root, bool, bool, error) {
	if r.root != nil {
		curInfo, err := os.Lstat(r.dir)
		if err != nil || !os.SameFile(r.rootInfo, curInfo) {
			if cerr := r.root.Close(); cerr != nil {
				_ = cerr // replacing stale/unlinked directory fd
			}
			r.root, r.rootInfo = nil, nil
		}
	}
	if r.root != nil {
		if acquireLock {
			if err := r.ensureLockLocked(); err != nil {
				return nil, false, false, err
			}
		}
		return r.root, true, false, nil
	}
	createdRoot := false
	if _, err := os.Lstat(r.dir); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, false, false, err
		}
		if !createDir {
			return nil, false, false, nil
		}
		if acquireLock {
			if err := r.ensureLockLocked(); err != nil {
				return nil, false, false, err
			}
		}
		if err := os.MkdirAll(r.dir, 0o700); err != nil {
			return nil, false, false, err
		}
		createdRoot = true
	} else if acquireLock {
		if err := r.ensureLockLocked(); err != nil {
			return nil, false, false, err
		}
	}
	rt, err := os.OpenRoot(r.dir)
	if err != nil {
		if !createDir && errors.Is(err, fs.ErrNotExist) {
			return nil, false, false, nil
		}
		return nil, false, false, err
	}
	info, err := rt.Stat(".")
	if err != nil {
		if cerr := rt.Close(); cerr != nil {
			_ = cerr // cleanup on failed stat
		}
		return nil, false, false, err
	}
	r.root, r.rootInfo = rt, info
	return rt, true, createdRoot, nil
}

func (r *Root) ensureLockLocked() error {
	if r.lockPath == "" || r.lockFile != nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(r.lockPath), 0o700); err != nil {
		return err
	}
	f, err := openAndLockExclusive(r.lockPath)
	if err != nil {
		return err
	}
	r.lockFile = f
	return nil
}

func (r *Root) openReadOnlyTemp() (*os.Root, bool, error) {
	if r.root != nil {
		if curInfo, err := os.Lstat(r.dir); err == nil && os.SameFile(r.rootInfo, curInfo) {
			return r.root, false, nil
		}
	}
	rt, err := os.OpenRoot(r.dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, err
	}
	return rt, true, nil
}

// checkFenceLocked verifies fence against the authoritative read-only FenceGate
// while r.mu is held (RLock or Lock).
func (r *Root) checkFenceLocked(ctx context.Context, fence FenceCheck) error {
	if r.gate == nil {
		return nil
	}
	if fence.RootDir == "" {
		fence.RootDir = r.CanonicalDir()
	}
	return r.gate.Check(ctx, fence)
}
