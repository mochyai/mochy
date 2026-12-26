package data

import (
	"bytes"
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
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Local is app.Cloud on a local filesystem directory: real Markdown files the
// user inspects and edits directly on disk (for example ~/.agents/memories).
// Every operation runs through os.Root, skips hidden entries, backslash names
// and symlinks, versions files by their SHA-256 hex digest, and publishes
// writes atomically via a synced temp file in the target directory.
//
// Local serves one flat root without per-owner subdirectories, so callers must
// pair it only with a single-tenant identity.
type Local struct {
	rootDir string
	mu      sync.RWMutex
}

var _ app.Cloud = (*Local)(nil)

// NewLocal returns a local memory store rooted at dir. The directory is not
// created until the first create write.
func NewLocal(dir string) (*Local, error) {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return nil, errors.New("memory: local root directory is required")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("memory: local root %q: %w", dir, err)
	}
	return &Local{rootDir: abs}, nil
}

// LocalRoot is the cleaned absolute path of the local memory directory.
func (l *Local) LocalRoot() string { return l.rootDir }

func localPath(ctx context.Context, p string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if strings.ContainsRune(p, '\\') {
		return "", domain.InputError{Err: fmt.Errorf("path %q must use forward slashes", p)}
	}
	rel, err := domain.ScopedPath(p)
	if err != nil {
		return "", err
	}
	if rel == "" {
		return "", domain.InputError{Err: errors.New("memory file path is empty")}
	}
	return rel, nil
}

func wrapRel(rel string, err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%s: %w", rel, fs.ErrNotExist)
	}
	return err
}

func (l *Local) openRoot(create bool) (*os.Root, error) {
	if create {
		if err := os.MkdirAll(l.rootDir, 0o700); err != nil {
			return nil, fmt.Errorf("memory: create root %s: %w", l.rootDir, err)
		}
	}
	return os.OpenRoot(l.rootDir)
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func hashAndStatFile(root *os.Root, rel string) (string, time.Time, error) {
	f, err := root.Open(rel)
	if err != nil {
		return "", time.Time{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", time.Time{}, err
	}
	if !info.Mode().IsRegular() {
		return "", time.Time{}, fs.ErrNotExist
	}
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", time.Time{}, err
	}
	return hex.EncodeToString(h.Sum(nil)), info.ModTime(), nil
}

func hashFile(root *os.Root, rel string) (string, error) {
	tok, _, err := hashAndStatFile(root, rel)
	return tok, err
}

// walkParents verifies every parent directory of rel is a real directory
// (never a symlink), creating missing segments when create is true.
func walkParents(root *os.Root, rel string, create bool) error {
	dir := path.Dir(rel)
	if dir == "." || dir == "" {
		return nil
	}
	var cur string
	for part := range strings.SplitSeq(dir, "/") {
		cur = path.Join(cur, part)
		info, err := root.Lstat(cur)
		if errors.Is(err, fs.ErrNotExist) {
			if !create {
				return fs.ErrNotExist
			}
			if mkErr := root.Mkdir(cur, 0o700); mkErr == nil {
				continue
			} else if !errors.Is(mkErr, fs.ErrExist) {
				return mkErr
			}
			if info, err = root.Lstat(cur); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		if !info.IsDir() {
			if !create {
				return fs.ErrNotExist
			}
			return fmt.Errorf("%s: not a directory", cur)
		}
	}
	return nil
}

// List walks every visible regular file under the root with its SHA-256 token.
// A missing root directory is an empty listing.
func (l *Local) List(ctx context.Context, _ kernel.OwnerID) (map[string]domain.ListedFile, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()

	root, err := l.openRoot(false)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]domain.ListedFile{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()

	out := map[string]domain.ListedFile{}
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, fs.ErrNotExist) {
				return nil
			}
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == "." {
			return nil
		}
		if name := d.Name(); strings.HasPrefix(name, ".") || strings.ContainsRune(name, '\\') {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		tok, modTime, err := hashAndStatFile(root, p)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		out[p] = domain.ListedFile{Token: tok, ModTime: modTime}
		return nil
	})
	return out, err
}

// Read returns the bytes and SHA-256 token of one visible regular file.
func (l *Local) Read(ctx context.Context, _ kernel.OwnerID, p string) ([]byte, string, error) {
	rel, err := localPath(ctx, p)
	if err != nil {
		return nil, "", err
	}
	l.mu.RLock()
	defer l.mu.RUnlock()

	root, err := l.openRoot(false)
	if err != nil {
		return nil, "", wrapRel(rel, err)
	}
	defer root.Close()
	if err := walkParents(root, rel, false); err != nil {
		return nil, "", wrapRel(rel, err)
	}
	if info, err := root.Lstat(rel); err != nil {
		return nil, "", wrapRel(rel, err)
	} else if !info.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%s: %w", rel, fs.ErrNotExist)
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, "", wrapRel(rel, err)
	}
	defer f.Close()
	if st, err := f.Stat(); err != nil {
		return nil, "", err
	} else if !st.Mode().IsRegular() {
		return nil, "", fmt.Errorf("%s: %w", rel, fs.ErrNotExist)
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return nil, "", err
	}
	return b, sha256Hex(b), nil
}

// PrepareWrite validates p and snapshots data; the returned CloudWrite writes
// atomically under strict CAS when invoked inside the caller's fenced
// transaction, and returns the deterministic SHA-256 content token.
func (l *Local) PrepareWrite(ctx context.Context, _ kernel.OwnerID, p string, data []byte, expected string) (app.CloudWrite, string, error) {
	rel, err := localPath(ctx, p)
	if err != nil {
		return nil, "", err
	}
	body := bytes.Clone(data)
	tok := sha256Hex(body)
	return func(ctx context.Context, _ store.Tx) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.writeRelLocked(ctx, rel, body, expected)
	}, tok, nil
}

// WriteIf acquires Local.mu once, runs preCheck (which must only perform
// read-only snapshot checks and never open a write Tx) while holding the lock,
// and then writes atomically under strict CAS via lock-free writeRelLocked.
func (l *Local) WriteIf(ctx context.Context, _ kernel.OwnerID, p string, data []byte, expected string, preCheck func(context.Context) error) error {
	rel, err := localPath(ctx, p)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return l.writeRelLocked(ctx, rel, data, expected)
}

// Write creates (when expected == "") or replaces (when expected matches the
// current SHA-256 token) the file at p atomically under strict CAS.
func (l *Local) Write(ctx context.Context, o kernel.OwnerID, p string, data []byte, expected string) error {
	return l.WriteIf(ctx, o, p, data, expected, nil)
}

func (l *Local) writeRelLocked(ctx context.Context, rel string, data []byte, expected string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	create := expected == ""
	root, err := l.openRoot(create)
	if err != nil {
		if !create && errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %w", rel, app.ErrConflict)
		}
		return err
	}
	defer root.Close()
	if err := walkParents(root, rel, create); err != nil {
		if !create && errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %w", rel, app.ErrConflict)
		}
		return fmt.Errorf("%s: %w", rel, err)
	}

	info, err := root.Lstat(rel)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if !create {
			return fmt.Errorf("%s: %w", rel, app.ErrConflict)
		}
	case err != nil:
		return err
	case !info.Mode().IsRegular():
		return fmt.Errorf("%s: not a regular file", rel)
	default:
		cur, err := hashFile(root, rel)
		if errors.Is(err, fs.ErrNotExist) {
			return fmt.Errorf("%s: %w", rel, app.ErrConflict)
		}
		if err != nil {
			return err
		}
		if create {
			return fmt.Errorf("%s: %w", rel, app.ErrConflict)
		}
		if cur != expected {
			return fmt.Errorf("%s: %w", rel, app.ErrConflict)
		}
		if cur == sha256Hex(data) {
			return nil
		}
	}

	tmp, err := writeTempFile(root, path.Dir(rel), data)
	if err != nil {
		return fmt.Errorf("%s: %w", rel, err)
	}
	if create {
		linkErr := root.Link(tmp, rel)
		rmErr := root.Remove(tmp)
		if linkErr != nil {
			if errors.Is(linkErr, fs.ErrExist) {
				return fmt.Errorf("%s: %w", rel, app.ErrConflict)
			}
			return fmt.Errorf("%s: %w", rel, linkErr)
		}
		return rmErr
	}
	if err := root.Rename(tmp, rel); err != nil {
		_ = root.Remove(tmp) // best-effort cleanup of temp file after failed rename
		return fmt.Errorf("%s: %w", rel, err)
	}
	return nil
}

func writeTempFile(root *os.Root, dir string, data []byte) (_ string, err error) {
	name := ".tmp-" + kernel.RandomHex(16)
	if dir != "." && dir != "" {
		name = path.Join(dir, name)
	}
	f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", err
	}
	defer func() {
		if cerr := f.Close(); err == nil && cerr != nil {
			err = cerr
		}
		if err != nil {
			_ = root.Remove(name) // best-effort cleanup of failed temp file
		}
	}()
	if _, err := f.Write(data); err != nil {
		return "", err
	}
	if err := f.Sync(); err != nil {
		return "", err
	}
	return name, nil
}

// DeleteIn removes the file at p under the global DB write Tx -> Local.mu lock
// order by delegating directly to Delete (which acquires Local.mu once).
func (l *Local) DeleteIn(ctx context.Context, _ store.Tx, o kernel.OwnerID, p string, expected string) error {
	return l.Delete(ctx, o, p, expected)
}

// DeleteIf acquires Local.mu once, runs preCheck (which must only perform
// read-only snapshot checks and never open a write Tx) while holding the lock,
// and then removes the file at p when its current SHA-256 token equals
// expected, pruning now-empty parent directories inside the root.
func (l *Local) DeleteIf(ctx context.Context, _ kernel.OwnerID, p string, expected string, preCheck func(context.Context) error) error {
	rel, err := localPath(ctx, p)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if preCheck != nil {
		if err := preCheck(ctx); err != nil {
			return err
		}
	}
	return l.deleteRelLocked(ctx, rel, expected)
}

// Delete removes the file at p when its current SHA-256 token equals expected,
// and prunes now-empty parent directories inside the root.
func (l *Local) Delete(ctx context.Context, o kernel.OwnerID, p string, expected string) error {
	return l.DeleteIf(ctx, o, p, expected, nil)
}

func (l *Local) deleteRelLocked(ctx context.Context, rel string, expected string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	root, err := l.openRoot(false)
	if err != nil {
		return wrapRel(rel, err)
	}
	defer root.Close()
	if err := walkParents(root, rel, false); err != nil {
		return wrapRel(rel, err)
	}
	info, err := root.Lstat(rel)
	if err != nil {
		return wrapRel(rel, err)
	}
	if info.IsDir() {
		return fmt.Errorf("%s: %w", rel, fs.ErrNotExist)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("%s: not a regular file", rel)
	}
	cur, err := hashFile(root, rel)
	if err != nil {
		return wrapRel(rel, err)
	}
	if cur != expected {
		return fmt.Errorf("%s: %w", rel, app.ErrConflict)
	}
	if err := root.Remove(rel); err != nil {
		return wrapRel(rel, err)
	}
	for dir := path.Dir(rel); dir != "." && dir != "/"; dir = path.Dir(dir) {
		if err := root.Remove(dir); err != nil {
			break
		}
	}
	return nil
}
