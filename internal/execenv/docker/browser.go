package docker

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strconv"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/sandboxhelper"
)

// maxSymlinkHops bounds the links one browser path resolves through.
const maxSymlinkHops = 8

var _ execenv.Browser = (*world)(nil)

// ListFiles lists path's direct children, directories and regular files
// only, links resolved; at most scanLimit are read.
func (w *world) ListFiles(ctx context.Context, requested string, scanLimit int) ([]execenv.BrowseEntry, bool, error) {
	clean, err := sandboxhelper.NormalizeBrowserPath(requested)
	if err != nil {
		return nil, false, err
	}
	resolved, st, err := w.resolveBrowserPath(ctx, clean)
	if err != nil {
		return nil, false, err
	}
	if !st.Mode.IsDir() {
		return nil, false, fmt.Errorf("%w: %s is not a directory", execenv.ErrNotRegular, clean)
	}
	if scanLimit <= 0 {
		scanLimit = 10000
	}
	if lsEntries, truncated, usedHelper, err := w.listHelperEntries(ctx, resolved, scanLimit); err != nil {
		return nil, false, fmt.Errorf("docker: list directory %s: %w", clean, err)
	} else if usedHelper {
		return collectHelperBrowserEntries(lsEntries, clean, resolved, func(listed string) (container.PathStat, error) {
			_, st, err := w.resolveBrowserPath(ctx, listed)
			return st, err
		}), truncated, nil
	}
	raw, truncated, err := w.listPOSIXChildNames(ctx, resolved, scanLimit)
	if err != nil {
		return nil, false, fmt.Errorf("docker: list directory %s: %w", clean, err)
	}
	return collectBrowserEntries(raw, clean, func(listed string) (container.PathStat, error) {
		_, st, err := w.resolveBrowserPath(ctx, listed)
		return st, err
	}), truncated, nil
}

// listHelperEntries uses mochy-helper ls when installed, returning full entry
// metadata so non-symlink children require zero extra ContainerStatPath RPCs.
func (w *world) listHelperEntries(ctx context.Context, resolved string, scanLimit int) ([]sandboxhelper.LSEntry, bool, bool, error) {
	hasHelper, err := w.p.ensureHelper(ctx, w.id)
	if err != nil || !hasHelper {
		return nil, false, false, nil
	}
	r, err := w.p.helper(ctx, w.id, []string{sandboxhelper.HelperBinPath, "ls", resolved, strconv.Itoa(scanLimit)}, nil)
	if err != nil {
		return nil, false, false, err
	}
	if r.code != 0 {
		return nil, false, false, nil
	}
	entries, truncated, derr := sandboxhelper.DecodeLSEntries(r.stdout)
	if derr != nil {
		return nil, false, false, nil
	}
	return entries, truncated, true, nil
}

// collectHelperBrowserEntries converts mochy-helper ls entries into BrowseEntry
// values without extra stat RPCs for non-symlinks, while still resolving
// symlinks and unconditionally filtering virtual filesystems (/proc, /sys, /dev).
func collectHelperBrowserEntries(lsEntries []sandboxhelper.LSEntry, clean, resolved string, resolveSymlink func(string) (container.PathStat, error)) []execenv.BrowseEntry {
	entries := make([]execenv.BrowseEntry, 0, len(lsEntries))
	for _, e := range lsEntries {
		if e.Name == "" || e.Name == "." || e.Name == ".." {
			continue
		}
		entryPath := sandboxhelper.JoinChild(clean, e.Name)
		listed := sandboxhelper.JoinChild(resolved, e.Name)
		if _, err := sandboxhelper.NormalizeBrowserPath(entryPath); err != nil {
			continue
		}
		if _, err := sandboxhelper.NormalizeBrowserPath(listed); err != nil {
			continue
		}
		if e.IsSymlink {
			st, err := resolveSymlink(listed)
			if err != nil || (!st.Mode.IsDir() && !st.Mode.IsRegular()) {
				continue
			}
			entries = append(entries, execenv.BrowseEntry{
				Name:      e.Name,
				Path:      entryPath,
				IsDir:     st.Mode.IsDir(),
				IsRegular: st.Mode.IsRegular(),
				Size:      st.Size,
				ModTime:   st.Mtime,
			})
			continue
		}
		if !e.IsDir && !e.IsRegular {
			continue
		}
		var modTime time.Time
		if e.ModUnix > 0 {
			modTime = time.Unix(e.ModUnix, 0).UTC()
		}
		entries = append(entries, execenv.BrowseEntry{
			Name:      e.Name,
			Path:      entryPath,
			IsDir:     e.IsDir,
			IsRegular: e.IsRegular,
			Size:      e.Size,
			ModTime:   modTime,
		})
	}
	return entries
}

// listPOSIXChildNames lists at most scanLimit child paths under resolved using
// a POSIX sh listing that works identically on Debian dash, Alpine ash, and bash.
func (w *world) listPOSIXChildNames(ctx context.Context, resolved string, scanLimit int) ([][]byte, bool, error) {
	r, err := w.p.helper(ctx, w.id, posixBrowserListCommand(resolved, scanLimit+1), nil)
	if err != nil {
		return nil, false, err
	}
	if r.code != 0 {
		return nil, false, fmt.Errorf("exit %d: %s", r.code, bytes.TrimSpace(r.stderr))
	}
	raw := bytes.Split(r.stdout, []byte{0})
	if len(raw) > 0 && len(raw[len(raw)-1]) == 0 {
		raw = raw[:len(raw)-1]
	} else if r.truncated && len(raw) > 0 {
		raw = raw[:len(raw)-1]
	}
	truncated := r.truncated || len(raw) > scanLimit
	if len(raw) > scanLimit {
		raw = raw[:scanLimit]
	}
	return raw, truncated, nil
}

// posixBrowserListScript lists direct children of $1 up to $2 entries using
// pure POSIX sh globs and NUL-delimited printf so it runs on Debian dash,
// Alpine ash, and bash alike without non-POSIX `read -d`.
const posixBrowserListScript = `dir=$1 limit=$2
cd -- "$dir" || exit 1
count=0
for f in * .[!.]* ..?*; do
  [ -e "$f" ] || [ -L "$f" ] || continue
  if [ "$dir" = "/" ]; then
    printf '/%s\0' "$f"
  else
    printf '%s/%s\0' "${dir%/}" "$f"
  fi
  count=$((count + 1))
  [ "$count" -ge "$limit" ] && break
done
exit 0`

// posixBrowserListCommand passes the path and limit as arguments, never
// interpolated into the script.
func posixBrowserListCommand(resolved string, limit int) []string {
	return []string{"sh", "-c", posixBrowserListScript, "file-preview-list", resolved, strconv.Itoa(limit)}
}

// collectBrowserEntries builds BrowseEntry values from listed child paths.
// Every child entry is always checked with normalizeBrowserPath so virtual
// filesystems (/proc, /sys, /dev) are excluded for both direct children and
// symlinks regardless of how the listing was produced.
func collectBrowserEntries(raw [][]byte, clean string, resolve func(string) (container.PathStat, error)) []execenv.BrowseEntry {
	entries := make([]execenv.BrowseEntry, 0, len(raw))
	for _, item := range raw {
		listed := string(item)
		name := childBase(listed)
		if name == "" || name == "." || name == ".." {
			continue
		}
		entryPath := sandboxhelper.JoinChild(clean, name)
		if _, err := sandboxhelper.NormalizeBrowserPath(entryPath); err != nil {
			continue
		}
		if _, err := sandboxhelper.NormalizeBrowserPath(listed); err != nil {
			continue
		}
		st, err := resolve(listed)
		if err != nil || !st.Mode.IsDir() && !st.Mode.IsRegular() {
			continue
		}
		entries = append(entries, execenv.BrowseEntry{
			Name:      name,
			Path:      entryPath,
			IsDir:     st.Mode.IsDir(),
			IsRegular: st.Mode.IsRegular(),
			Size:      st.Size,
			ModTime:   st.Mtime,
		})
	}
	return entries
}

// childBase returns the final path segment of a listed child without path.Clean
// collapsing trailing whitespace or newlines in unusual filenames.
func childBase(p string) string {
	idx := strings.LastIndexByte(p, '/')
	if idx < 0 {
		return p
	}
	return p[idx+1:]
}

// OpenFile streams a regular file out of the container.
func (w *world) OpenFile(ctx context.Context, requested string) (execenv.BrowseFile, error) {
	clean, err := sandboxhelper.NormalizeBrowserPath(requested)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	resolved, st, err := w.resolveBrowserPath(ctx, clean)
	if err != nil {
		return execenv.BrowseFile{}, err
	}
	if !st.Mode.IsRegular() {
		return execenv.BrowseFile{}, fmt.Errorf("%w: %s is not a regular file", execenv.ErrNotRegular, clean)
	}
	res, err := w.p.cli.CopyFromContainer(ctx, w.id, client.CopyFromContainerOptions{SourcePath: resolved})
	if err != nil {
		if cerrdefs.IsNotFound(err) {
			return execenv.BrowseFile{}, fmt.Errorf("docker: open %s: %w", clean, fs.ErrNotExist)
		}
		return execenv.BrowseFile{}, fmt.Errorf("docker: open file %s: %w", clean, classify(err))
	}
	rc := res.Content
	tr := tar.NewReader(rc)
	hdr, err := tr.Next()
	if err != nil {
		rc.Close()
		if errors.Is(err, io.EOF) {
			return execenv.BrowseFile{}, fmt.Errorf("docker: empty archive for %s: %w", clean, fs.ErrNotExist)
		}
		return execenv.BrowseFile{}, fmt.Errorf("docker: read archive header for %s: %w", clean, err)
	}
	if !hdr.FileInfo().Mode().IsRegular() {
		rc.Close()
		return execenv.BrowseFile{}, fmt.Errorf("%w: %s is not a regular file", execenv.ErrNotRegular, clean)
	}
	if hdr.Size != st.Size {
		rc.Close()
		return execenv.BrowseFile{}, fmt.Errorf("docker: file changed while opening %s", clean)
	}
	return execenv.BrowseFile{
		ReadCloser: tarEntry{Reader: io.LimitReader(tr, hdr.Size), Closer: rc},
		Entry:      execenv.BrowseEntry{Name: path.Base(clean), Path: clean, IsRegular: true, Size: hdr.Size, ModTime: st.Mtime},
	}, nil
}

type tarEntry struct {
	io.Reader
	io.Closer
}

func (w *world) resolveBrowserPath(ctx context.Context, requested string) (string, container.PathStat, error) {
	return resolveBrowserPathWithStat(requested, func(value string) (container.PathStat, error) {
		res, err := w.p.cli.ContainerStatPath(ctx, w.id, client.ContainerStatPathOptions{Path: value})
		return res.Stat, err
	})
}

// resolveBrowserPathWithStat resolves symbolic links one segment at a
// time, at most maxSymlinkHops of them, and checks every rewritten path
// again, so a link cannot lead into a refused file system.
func resolveBrowserPathWithStat(requested string, statPath func(string) (container.PathStat, error)) (string, container.PathStat, error) {
	current, err := sandboxhelper.NormalizeBrowserPath(requested)
	if err != nil {
		return "", container.PathStat{}, err
	}
	hops := 0
	for {
		if current == "/" {
			st, err := statBrowserPath(statPath, current)
			return current, st, err
		}
		parts := strings.Split(strings.TrimPrefix(current, "/"), "/")
		resolved := "/"
		var final container.PathStat
		rewritten := false
		for i, part := range parts {
			candidate := path.Join(resolved, part)
			st, err := statBrowserPath(statPath, candidate)
			if err != nil {
				return "", container.PathStat{}, err
			}
			if st.LinkTarget == "" {
				resolved, final = candidate, st
				continue
			}
			hops++
			if hops > maxSymlinkHops {
				return "", container.PathStat{}, fmt.Errorf("%w: too many symbolic links", execenv.ErrPathRefused)
			}
			target := st.LinkTarget
			if !path.IsAbs(target) {
				target = path.Join(path.Dir(candidate), target)
			}
			if i+1 < len(parts) {
				target = path.Join(target, path.Join(parts[i+1:]...))
			}
			if current, err = sandboxhelper.NormalizeBrowserPath(target); err != nil {
				return "", container.PathStat{}, err
			}
			rewritten = true
			break
		}
		if !rewritten {
			return resolved, final, nil
		}
	}
}

func statBrowserPath(statPath func(string) (container.PathStat, error), value string) (container.PathStat, error) {
	st, err := statPath(value)
	if err == nil {
		return st, nil
	}
	if cerrdefs.IsNotFound(err) {
		return container.PathStat{}, fmt.Errorf("docker: %s: %w", value, fs.ErrNotExist)
	}
	return container.PathStat{}, fmt.Errorf("docker: stat %s: %w", value, classify(err))
}
