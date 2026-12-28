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

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/environment/sandbox/posix"
	"github.com/mochyai/mochy/internal/execenv"
)

var _ execenv.Browser = (*world)(nil)

func browserStatFromPathStat(st container.PathStat) posix.BrowserStat {
	return posix.BrowserStat{
		IsSymlink:  st.LinkTarget != "" || st.Mode&fs.ModeSymlink != 0,
		LinkTarget: st.LinkTarget,
		IsDir:      st.Mode.IsDir(),
		IsRegular:  st.Mode.IsRegular(),
		Size:       st.Size,
		ModTime:    st.Mtime,
	}
}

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
	if !st.IsDir {
		return nil, false, fmt.Errorf("%w: %s is not a directory", execenv.ErrNotRegular, clean)
	}
	if scanLimit <= 0 {
		scanLimit = 10000
	}
	resolveChild := func(listed string) (posix.BrowserStat, error) {
		_, st, err := w.resolveBrowserPath(ctx, listed)
		return st, err
	}
	if lsEntries, truncated, usedHelper, err := w.listHelperEntries(ctx, resolved, scanLimit); err != nil {
		return nil, false, fmt.Errorf("docker: list directory %s: %w", clean, err)
	} else if usedHelper {
		return posix.CollectHelperBrowserEntries(lsEntries, clean, resolved, resolveChild), truncated, nil
	}
	names, truncated, err := w.listPOSIXChildNames(ctx, resolved, scanLimit)
	if err != nil {
		return nil, false, fmt.Errorf("docker: list directory %s: %w", clean, err)
	}
	return posix.CollectBrowserEntries(names, clean, resolved, resolveChild), truncated, nil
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
	if r.Code != 0 {
		return nil, false, false, nil
	}
	entries, truncated, derr := sandboxhelper.DecodeLSEntries(r.Stdout)
	if derr != nil {
		return nil, false, false, nil
	}
	return entries, truncated, true, nil
}

// listPOSIXChildNames lists at most scanLimit child names under resolved using
// a POSIX sh listing that works identically on Debian dash, Alpine ash, and bash.
func (w *world) listPOSIXChildNames(ctx context.Context, resolved string, scanLimit int) ([]string, bool, error) {
	r, err := w.p.helper(ctx, w.id, posixBrowserListCommand(resolved, scanLimit+1), nil)
	if err != nil {
		return nil, false, err
	}
	if r.Code != 0 {
		return nil, false, fmt.Errorf("exit %d: %s", r.Code, bytes.TrimSpace(r.Stderr))
	}
	raw := bytes.Split(r.Stdout, []byte{0})
	if len(raw) > 0 && len(raw[len(raw)-1]) == 0 {
		raw = raw[:len(raw)-1]
	} else if r.Truncated && len(raw) > 0 {
		raw = raw[:len(raw)-1]
	}
	truncated := r.Truncated || len(raw) > scanLimit
	if len(raw) > scanLimit {
		raw = raw[:scanLimit]
	}
	names := make([]string, 0, len(raw))
	for _, item := range raw {
		if name := childBase(string(item)); name != "" {
			names = append(names, name)
		}
	}
	return names, truncated, nil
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
	if !st.IsRegular {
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
		Entry:      execenv.BrowseEntry{Name: path.Base(clean), Path: clean, IsRegular: true, Size: hdr.Size, ModTime: st.ModTime},
	}, nil
}

type tarEntry struct {
	io.Reader
	io.Closer
}

func classifyBrowserStat(value string, st container.PathStat, err error) (posix.BrowserStat, error) {
	if err == nil {
		return browserStatFromPathStat(st), nil
	}
	if cerrdefs.IsNotFound(err) {
		return posix.BrowserStat{}, fmt.Errorf("docker: %s: %w", value, fs.ErrNotExist)
	}
	return posix.BrowserStat{}, fmt.Errorf("docker: stat %s: %w", value, classify(err))
}

func (w *world) resolveBrowserPath(ctx context.Context, requested string) (string, posix.BrowserStat, error) {
	return posix.ResolveBrowserPath(requested, func(value string) (posix.BrowserStat, error) {
		res, err := w.p.cli.ContainerStatPath(ctx, w.id, client.ContainerStatPathOptions{Path: value})
		return classifyBrowserStat(value, res.Stat, err)
	})
}
