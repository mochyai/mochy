//go:build darwin || linux || windows

package localroot

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"syscall"

	"github.com/mochyai/mochy/internal/kernel"
)

// EnsureDir creates the managed root directory (0o700) if missing, acquires
// the configured lockfile, and verifies the directory opens cleanly via os.Root.
func (r *Root) EnsureDir() error {
	if r == nil {
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s := exclusiveScope{r: r}
	defer s.close()
	_, _, err := s.open(true, true)
	return err
}

// List enumerates all regular non-hidden files inside the managed directory.
// If the directory does not exist yet, it returns an empty map without
// creating the directory.
func (r *Root) List() (map[string]FileMeta, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, err := r.openExistingRoot()
	if err != nil || rt == nil {
		return map[string]FileMeta{}, err
	}
	defer rt.Close()
	return listInRoot(rt)
}

func (h ExclusiveHandle) List() (map[string]FileMeta, error) {
	rt, _, err := h.s.open(false, false)
	if err != nil || rt == nil {
		return map[string]FileMeta{}, err
	}
	return listInRoot(rt)
}

// ListPaths returns relative paths of all regular non-hidden files inside the
// managed directory without reading or hashing file contents.
func (h ExclusiveHandle) ListPaths() ([]string, error) {
	rt, _, err := h.s.open(false, false)
	if err != nil || rt == nil {
		return nil, err
	}
	var paths []string
	if err := walkRegularInRoot(rt, ".", func(rel string) error {
		paths = append(paths, rel)
		return nil
	}); err != nil {
		return nil, err
	}
	return paths, nil
}

func walkRegularInRoot(rt *os.Root, relDir string, visit func(rel string) error) error {
	f, err := rt.Open(relDir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) && relDir == "." {
			return nil
		}
		return err
	}
	entries, rerr := f.ReadDir(-1)
	cerr := f.Close()
	if rerr != nil {
		return rerr
	}
	if cerr != nil {
		return cerr
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	for _, ent := range entries {
		name := ent.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		child := name
		if relDir != "." {
			child = relDir + "/" + name
		}
		fi, lerr := rt.Lstat(child)
		if lerr != nil {
			if errors.Is(lerr, fs.ErrNotExist) {
				continue
			}
			return lerr
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if fi.IsDir() {
			if err := walkRegularInRoot(rt, child, visit); err != nil {
				return err
			}
			continue
		}
		if !fi.Mode().IsRegular() {
			continue
		}
		if err := visit(child); err != nil {
			return err
		}
	}
	return nil
}

func listInRoot(rt *os.Root) (map[string]FileMeta, error) {
	out := map[string]FileMeta{}
	err := walkRegularInRoot(rt, ".", func(child string) error {
		meta, merr := inspectRegularInRoot(rt, child)
		if merr != nil {
			if errors.Is(merr, fs.ErrNotExist) {
				return nil
			}
			return merr
		}
		out[child] = meta
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// Read returns the bytes and full FileMeta of relPath, or fs.ErrNotExist if
// missing (never creating the root directory).
func (r *Root) Read(relPath string) ([]byte, FileMeta, error) {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return nil, FileMeta{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, err := r.openExistingRoot()
	if err != nil {
		return nil, FileMeta{}, err
	}
	if rt == nil {
		return nil, FileMeta{}, fs.ErrNotExist
	}
	defer rt.Close()
	return readRegularInRoot(rt, rel)
}

// Stat returns FileMeta for relPath without reading bytes into callers.
func (r *Root) Stat(relPath string) (FileMeta, error) {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return FileMeta{}, err
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, err := r.openExistingRoot()
	if err != nil {
		return FileMeta{}, err
	}
	if rt == nil {
		return FileMeta{}, fs.ErrNotExist
	}
	defer rt.Close()
	return inspectRegularInRoot(rt, rel)
}

func readRegularInRoot(rt *os.Root, rel string) ([]byte, FileMeta, error) {
	f, err := openNoFollowInRoot(rt, rel)
	if err != nil {
		return nil, FileMeta{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, FileMeta{}, err
	}
	if !fi.Mode().IsRegular() {
		return nil, FileMeta{}, fmt.Errorf("%w: %q is not a regular file", ErrInvalidPath, rel)
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return nil, FileMeta{}, err
	}
	nodeID, fileID := fileIDsOfFile(f, fi)
	return data, FileMeta{
		RelPath: rel,
		Size:    int64(len(data)),
		Token:   SHA256Hex(data),
		NodeID:  nodeID,
		FileID:  fileID,
	}, nil
}

func inspectRegularInRoot(rt *os.Root, rel string) (FileMeta, error) {
	f, err := openNoFollowInRoot(rt, rel)
	if err != nil {
		return FileMeta{}, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return FileMeta{}, err
	}
	if !fi.Mode().IsRegular() {
		return FileMeta{}, fmt.Errorf("%w: %q is not a regular file", ErrInvalidPath, rel)
	}
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return FileMeta{}, err
	}
	nodeID, fileID := fileIDsOfFile(f, fi)
	return FileMeta{
		RelPath: rel,
		Size:    n,
		Token:   hex.EncodeToString(h.Sum(nil)),
		NodeID:  nodeID,
		FileID:  fileID,
	}, nil
}

// SHA256Hex returns the lowercase hexadecimal SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Write atomically writes data to relPath inside os.Root using expectedToken
// CAS ("" means create-only) and authoritative fence verification.
func (r *Root) Write(ctx context.Context, relPath string, data []byte, expectedToken string, fence FenceCheck) (string, error) {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return "", err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkFenceLocked(ctx, fence); err != nil {
		return "", err
	}
	rt, createdRoot, err := r.openRootLocked(true, true)
	if err != nil {
		return "", err
	}
	defer rt.Close()
	return writeAtomicInRoot(r.dir, rt, rel, data, expectedToken, createdRoot, true)
}

// Delete removes relPath inside os.Root if its SHA-256 token matches
// expectedToken (empty skips token equality check) and fence holds, pruning
// empty parent dirs and syncing the parent directory on Unix.
func (r *Root) Delete(ctx context.Context, relPath string, expectedToken string, fence FenceCheck) error {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.checkFenceLocked(ctx, fence); err != nil {
		return err
	}
	rt, _, err := r.openRootLocked(false, true)
	if err != nil {
		return err
	}
	if rt == nil {
		return fs.ErrNotExist
	}
	defer rt.Close()
	cur, err := inspectRegularInRoot(rt, rel)
	if err != nil {
		return err
	}
	if expectedToken != "" && cur.Token != expectedToken {
		return fmt.Errorf("%w: token mismatch for %q", ErrConflict, rel)
	}
	if err := rt.Remove(rel); err != nil {
		return err
	}
	pruneEmptyParents(rt, rel)
	return fsyncDeepestExistingDir(rt, path.Dir(rel))
}

// Stat returns FileMeta for relPath while h holds Root's exclusive lock.
func (h ExclusiveHandle) Stat(relPath string) (FileMeta, error) {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return FileMeta{}, err
	}
	rt, _, err := h.s.open(false, false)
	if err != nil {
		return FileMeta{}, err
	}
	if rt == nil {
		return FileMeta{}, fs.ErrNotExist
	}
	return inspectRegularInRoot(rt, rel)
}

// StageTemp writes and fsyncs a sibling temporary file while h holds Root's
// exclusive lock.
func (h ExclusiveHandle) StageTemp(ctx context.Context, targetRel string, data []byte, fence FenceCheck) (*StagedTemp, error) {
	return h.s.stageTemp(ctx, targetRel, data, fence)
}

// CommitTemp commits st onto targetRel while h holds Root's exclusive lock.
func (h ExclusiveHandle) CommitTemp(ctx context.Context, st *StagedTemp, targetRel, expectedToken, expectedNodeID string, fence FenceCheck, check func(context.Context) error) error {
	return h.s.commitTemp(ctx, st, targetRel, expectedToken, expectedNodeID, fence, check)
}

// SyncParentDir flushes the deepest existing ancestor of relPath while h holds
// Root's exclusive lock.
func (h ExclusiveHandle) SyncParentDir(relPath string) error {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return err
	}
	rt, _, err := h.s.open(false, true)
	if err != nil || rt == nil {
		return err
	}
	return fsyncDeepestExistingDir(rt, path.Dir(rel))
}

// AbortTemp removes st.TempRel best-effort while h holds Root's exclusive lock.
func (h ExclusiveHandle) AbortTemp(st *StagedTemp) {
	h.s.abortTemp(st)
}

// RemoveFile deletes relPath (verifying expectedToken and optional
// expectedNodeID when non-empty) and flushes the parent directory while h
// holds Root's exclusive lock.
func (h ExclusiveHandle) RemoveFile(ctx context.Context, targetRel, expectedToken, expectedNodeID string, fence FenceCheck) error {
	rel, err := ScopedPath(targetRel)
	if err != nil {
		return err
	}
	if err := h.s.r.checkFenceLocked(ctx, fence); err != nil {
		return err
	}
	rt, _, err := h.s.open(false, true)
	if err != nil {
		return err
	}
	if rt == nil {
		return fs.ErrNotExist
	}
	cur, err := inspectRegularInRoot(rt, rel)
	if err != nil {
		return err
	}
	if expectedToken != "" && cur.Token != expectedToken {
		return fmt.Errorf("%w: token mismatch for %q", ErrConflict, rel)
	}
	if expectedNodeID != "" && cur.NodeID != expectedNodeID {
		return fmt.Errorf("%w: node mismatch for %q", ErrConflict, rel)
	}
	if err := rt.Remove(rel); err != nil {
		return err
	}
	pruneEmptyParents(rt, rel)
	return fsyncDeepestExistingDir(rt, path.Dir(rel))
}

// StageTemp writes and fsyncs a sibling temporary file inside os.Root so its
// physical NodeID and SHA-256 token can be recorded before replacing the target.
func (r *Root) StageTemp(ctx context.Context, targetRel string, data []byte, fence FenceCheck) (*StagedTemp, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &exclusiveScope{r: r}
	defer s.close()
	return s.stageTemp(ctx, targetRel, data, fence)
}

func (s *exclusiveScope) stageTemp(ctx context.Context, targetRel string, data []byte, fence FenceCheck) (*StagedTemp, error) {
	rel, err := ScopedPath(targetRel)
	if err != nil {
		return nil, err
	}
	if err := s.r.checkFenceLocked(ctx, fence); err != nil {
		return nil, err
	}
	rt, createdRoot, err := s.open(true, true)
	if err != nil {
		return nil, err
	}
	parent := path.Dir(rel)
	var created []string
	if parent != "." {
		created, err = mkdirAllTracked(rt, parent)
		if err != nil {
			return nil, err
		}
	}
	tmpRel := tempSiblingName(rel)
	nodeID, err := writeAndSyncTemp(rt, tmpRel, data)
	if err != nil {
		return nil, err
	}
	return &StagedTemp{
		TempRel:      tmpRel,
		TargetToken:  SHA256Hex(data),
		TargetNodeID: nodeID,
		TargetBytes:  int64(len(data)),
		CreatedRoot:  createdRoot,
		CreatedDirs:  created,
		dir:          s.r,
	}, nil
}

// CommitTemp atomically publishes a staged sibling temp file onto targetRel
// after verifying the authoritative fence and the live on-disk precondition
// (expectedToken, expectedNodeID), then fsyncs any newly created directory
// chain and the parent directory on Unix.
// An optional check callback runs under r.mu right before inspecting disk so
// callers can verify DB pending-record CAS in the same critical section.
// Any failed precondition cleans up st.TempRel best-effort.
func (r *Root) CommitTemp(ctx context.Context, st *StagedTemp, targetRel, expectedToken, expectedNodeID string, fence FenceCheck, check func(context.Context) error) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := &exclusiveScope{r: r}
	defer s.close()
	return s.commitTemp(ctx, st, targetRel, expectedToken, expectedNodeID, fence, check)
}

func (s *exclusiveScope) abortTemp(st *StagedTemp) {
	if st == nil || st.closed {
		return
	}
	st.closed = true
	if s.rt != nil {
		removeBestEffort(s.rt, st.TempRel)
		return
	}
	if rt, err := s.r.openExistingRoot(); err == nil && rt != nil {
		defer rt.Close()
		removeBestEffort(rt, st.TempRel)
	}
}

func (s *exclusiveScope) commitTemp(ctx context.Context, st *StagedTemp, targetRel, expectedToken, expectedNodeID string, fence FenceCheck, check func(context.Context) error) error {
	r := s.r
	rel, err := ScopedPath(targetRel)
	if err != nil {
		s.abortTemp(st)
		return err
	}
	if check != nil {
		if err := check(ctx); err != nil {
			s.abortTemp(st)
			return err
		}
	}
	if r.afterSyncHook != nil {
		r.afterSyncHook(rel)
	}
	if err := ctx.Err(); err != nil {
		s.abortTemp(st)
		return err
	}
	if err := r.checkFenceLocked(ctx, fence); err != nil {
		s.abortTemp(st)
		return err
	}
	rt, _, err := s.open(false, true)
	if err != nil || rt == nil {
		s.abortTemp(st)
		return fmt.Errorf("%w: managed root missing for commit", ErrConflict)
	}
	if err := verifyTargetLocked(rt, rel, expectedToken, expectedNodeID); err != nil {
		s.abortTemp(st)
		return err
	}
	if err := linkOrRenameTemp(rt, st.TempRel, rel, expectedToken == ""); err != nil {
		s.abortTemp(st)
		return err
	}
	st.closed = true
	return syncDirChain(r.dir, rt, st.CreatedRoot, st.CreatedDirs, path.Dir(rel))
}

// SyncParentDir fsyncs the deepest existing ancestor of relPath inside os.Root
// (no-op if root directory does not exist yet).
func (r *Root) SyncParentDir(relPath string) error {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	rt, _, err := r.openRootLocked(false, true)
	if err != nil || rt == nil {
		return err
	}
	defer rt.Close()
	return fsyncDeepestExistingDir(rt, path.Dir(rel))
}

// Abort removes an uncommitted staged temp file best-effort.
func (st *StagedTemp) Abort() {
	if st == nil {
		return
	}
	st.dir.mu.Lock()
	defer st.dir.mu.Unlock()
	if st.closed {
		return
	}
	st.closed = true
	if rt, err := st.dir.openExistingRoot(); err == nil && rt != nil {
		defer rt.Close()
		removeBestEffort(rt, st.TempRel)
	}
}

func verifyTargetLocked(rt *os.Root, rel, expectedToken, expectedNodeID string) error {
	cur, err := inspectRegularInRoot(rt, rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if expectedToken != "" || expectedNodeID != "" {
			return fmt.Errorf("%w: %q disappeared before publish", ErrConflict, rel)
		}
		return nil
	case err != nil:
		return err
	default:
		if expectedToken == "" {
			return fmt.Errorf("%w: %q already exists", ErrConflict, rel)
		}
		if cur.Token != expectedToken {
			return fmt.Errorf("%w: token changed for %q", ErrConflict, rel)
		}
		if expectedNodeID != "" && cur.NodeID != expectedNodeID {
			return fmt.Errorf("%w: node changed for %q", ErrConflict, rel)
		}
		return nil
	}
}

func linkOrRenameTemp(rt *os.Root, tmpRel, rel string, createOnly bool) error {
	if createOnly {
		err := rt.Link(tmpRel, rel)
		removeBestEffort(rt, tmpRel)
		if errors.Is(err, fs.ErrExist) {
			return fmt.Errorf("%w: %q already exists", ErrConflict, rel)
		}
		return err
	}
	if err := rt.Rename(tmpRel, rel); err != nil {
		removeBestEffort(rt, tmpRel)
		return err
	}
	return nil
}

func writeAtomicInRoot(rootDir string, rt *os.Root, rel string, data []byte, expectedToken string, createdRoot, syncDir bool) (string, error) {
	parent := path.Dir(rel)
	var created []string
	var err error
	if parent != "." {
		created, err = mkdirAllTracked(rt, parent)
		if err != nil {
			return "", err
		}
	}
	if err := verifyTargetLocked(rt, rel, expectedToken, ""); err != nil {
		return "", err
	}
	tmpRel := tempSiblingName(rel)
	if _, err := writeAndSyncTemp(rt, tmpRel, data); err != nil {
		return "", err
	}
	if err := linkOrRenameTemp(rt, tmpRel, rel, expectedToken == ""); err != nil {
		return "", err
	}
	if syncDir {
		if err := syncDirChain(rootDir, rt, createdRoot, created, parent); err != nil {
			return "", err
		}
	}
	return SHA256Hex(data), nil
}

// ReadWithRoot runs fn with an opened *os.Root under r.mu read lock without
// creating the managed directory.
func (r *Root) ReadWithRoot(fn func(rt *os.Root, exists bool) error) error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	rt, err := r.openExistingRoot()
	if err != nil {
		return err
	}
	if rt == nil {
		return fn(nil, false)
	}
	defer rt.Close()
	return fn(rt, true)
}

// WriteFencedAtomic writes data to relPath inside os.Root using the canonical
// sequence under exclusive r.mu.Lock(): check guard, stage and fsync a sibling
// temp file, verify FenceGate, re-check ctx.Err(), then link/rename and sync
// the directory chain.
func (r *Root) WriteFencedAtomic(ctx context.Context, relPath string, data []byte, fence FenceCheck, checkGuard func(rt *os.Root, rel string) (createOnly bool, err error)) error {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.writeFencedLocked(ctx, rel, data, fence, checkGuard, nil)
}

func (r *Root) writeFencedLocked(
	ctx context.Context,
	rel string,
	data []byte,
	fence FenceCheck,
	checkGuard func(rt *os.Root, rel string) (createOnly bool, err error),
	preCommit func() error,
) error {
	rt, createdRoot, err := r.openRootLocked(true, true)
	if err != nil {
		return err
	}
	defer rt.Close()
	var createOnly bool
	if checkGuard != nil {
		createOnly, err = checkGuard(rt, rel)
		if err != nil {
			return err
		}
	}
	parent := path.Dir(rel)
	var created []string
	if parent != "." {
		created, err = mkdirAllTracked(rt, parent)
		if err != nil {
			return err
		}
	}
	tmpRel := tempSiblingName(rel)
	if _, err := writeAndSyncTemp(rt, tmpRel, data); err != nil {
		return err
	}
	if r.afterSyncHook != nil {
		r.afterSyncHook(rel)
	}
	if err := r.checkFenceLocked(ctx, fence); err != nil {
		removeBestEffort(rt, tmpRel)
		return err
	}
	if err := ctx.Err(); err != nil {
		removeBestEffort(rt, tmpRel)
		return err
	}
	if preCommit != nil {
		if err := preCommit(); err != nil {
			removeBestEffort(rt, tmpRel)
			return err
		}
	}
	if err := linkOrRenameTemp(rt, tmpRel, rel, createOnly); err != nil {
		return err
	}
	return syncDirChain(r.dir, rt, createdRoot, created, parent)
}

// RemoveFencedAtomic removes relPath inside os.Root using the canonical
// sequence under exclusive r.mu.Lock(): check guard, verify FenceGate,
// re-check ctx.Err(), then remove and sync the deepest existing ancestor.
func (r *Root) RemoveFencedAtomic(ctx context.Context, relPath string, fence FenceCheck, checkGuard func(rt *os.Root, rel string) error) error {
	rel, err := ScopedPath(relPath)
	if err != nil {
		return err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	return r.removeFencedLocked(ctx, rel, fence, checkGuard, nil)
}

func (r *Root) removeFencedLocked(
	ctx context.Context,
	rel string,
	fence FenceCheck,
	checkGuard func(rt *os.Root, rel string) error,
	preCommit func() error,
) error {
	rt, _, err := r.openRootLocked(false, true)
	if err != nil {
		return err
	}
	if rt == nil {
		return fs.ErrNotExist
	}
	defer rt.Close()
	if checkGuard != nil {
		if err := checkGuard(rt, rel); err != nil {
			return err
		}
	}
	if r.afterSyncHook != nil {
		r.afterSyncHook(rel)
	}
	if err := r.checkFenceLocked(ctx, fence); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if preCommit != nil {
		if err := preCommit(); err != nil {
			return err
		}
	}
	if err := rt.Remove(rel); err != nil {
		return err
	}
	pruneEmptyParents(rt, rel)
	return fsyncDeepestExistingDir(rt, path.Dir(rel))
}

func writeAndSyncTemp(rt *os.Root, tmpRel string, data []byte) (string, error) {
	f, err := rt.OpenFile(tmpRel, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		removeBestEffort(rt, tmpRel)
		return "", err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		removeBestEffort(rt, tmpRel)
		return "", err
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		removeBestEffort(rt, tmpRel)
		return "", err
	}
	nodeID, _ := fileIDsOfFile(f, fi)
	if err := f.Close(); err != nil {
		removeBestEffort(rt, tmpRel)
		return "", err
	}
	return nodeID, nil
}

// mkdirAllTracked creates missing segments of dirRel inside rt and returns the
// newly created relative paths in top-down order.
func mkdirAllTracked(rt *os.Root, dirRel string) ([]string, error) {
	if dirRel == "" || dirRel == "." {
		return nil, nil
	}
	parts := strings.Split(dirRel, "/")
	var created []string
	cur := ""
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if cur == "" {
			cur = seg
		} else {
			cur = cur + "/" + seg
		}
		if _, err := rt.Lstat(cur); err != nil {
			if !errors.Is(err, fs.ErrNotExist) {
				return created, err
			}
			if merr := rt.Mkdir(cur, 0o700); merr != nil {
				if !errors.Is(merr, fs.ErrExist) {
					return created, merr
				}
			} else {
				created = append(created, cur)
			}
		}
	}
	return created, nil
}

// syncDirChain flushes the root's parent directory on first creation, newly
// created subdirectories top-down, and the target parent directory (or deepest
// existing ancestor if missing).
func syncDirChain(rootDir string, rt *os.Root, createdRoot bool, created []string, parentRel string) error {
	if createdRoot && rootDir != "" {
		if err := syncHostDir(filepath.Dir(rootDir)); err != nil {
			return err
		}
		if err := fsyncDirByRoot(rt, "."); err != nil {
			return err
		}
	}
	if len(created) > 0 {
		// Sync the parent of the first newly created directory as well.
		if baseParent := path.Dir(created[0]); baseParent != "" {
			if err := fsyncDeepestExistingDir(rt, baseParent); err != nil {
				return err
			}
		}
		for _, d := range created {
			if err := fsyncDirByRoot(rt, d); err != nil {
				return err
			}
		}
	}
	return fsyncDeepestExistingDir(rt, parentRel)
}

// fsyncDeepestExistingDir flushes the deepest existing directory from dirRel
// walking up to ".". This guarantees durability after unlink/prune or on
// crash-retry when a previously deleted file already returns fs.ErrNotExist.
func fsyncDeepestExistingDir(rt *os.Root, dirRel string) error {
	cur := dirRel
	if cur == "" {
		cur = "."
	}
	for {
		err := fsyncDirByRoot(rt, cur)
		if err == nil {
			return nil
		}
		if !errors.Is(err, fs.ErrNotExist) || cur == "." || cur == "/" {
			return err
		}
		cur = path.Dir(cur)
	}
}

func tempSiblingName(rel string) string {
	parent := path.Dir(rel)
	name := ".mochy-tmp-" + string(kernel.NewID[kernel.NodeID]("t"))
	if parent == "." {
		return name
	}
	return parent + "/" + name
}

func removeBestEffort(rt *os.Root, rel string) {
	if err := rt.Remove(rel); err != nil && !errors.Is(err, fs.ErrNotExist) {
		_ = err // best-effort temp file cleanup
	}
}

func pruneEmptyParents(rt *os.Root, rel string) {
	for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if err := rt.Remove(dir); err != nil {
			if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTEMPTY) || errors.Is(err, syscall.EEXIST) || errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EACCES) {
				return
			}
			return
		}
	}
}
