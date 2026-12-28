package posix

import (
	"fmt"
	"path"
	"strings"
	"time"

	sandboxhelper "github.com/mochyai/mochy/internal/environment/sandbox/helper"
	"github.com/mochyai/mochy/internal/execenv"
)

// MaxSymlinkHops bounds the links one browser path resolves through.
const MaxSymlinkHops = 8

// BrowserStat is the provider-neutral stat snapshot used by browser path
// resolution and listing helpers.
type BrowserStat struct {
	IsSymlink  bool
	LinkTarget string
	IsDir      bool
	IsRegular  bool
	Size       int64
	ModTime    time.Time
}

// ResolveBrowserPath resolves symbolic links one segment at a time (at most
// MaxSymlinkHops hops), expanding symlink targets onto the remaining segment
// queue without pre-collapsing ".." across unresolved symlinks, and validating
// every visited path via NormalizeBrowserPath so a symlink cannot enter /proc,
// /sys, or /dev.
func ResolveBrowserPath(requested string, statPath func(string) (BrowserStat, error)) (string, BrowserStat, error) {
	current, err := sandboxhelper.NormalizeBrowserPath(requested)
	if err != nil {
		return "", BrowserStat{}, err
	}
	resolved := "/"
	var queue []string
	if current != "/" {
		queue = strings.Split(strings.TrimPrefix(current, "/"), "/")
	}
	var final BrowserStat
	haveFinal := false
	hops := 0
	for len(queue) > 0 {
		part := queue[0]
		queue = queue[1:]
		if part == "" || part == "." {
			continue
		}
		if part == ".." {
			resolved = path.Dir(resolved)
			if _, err := sandboxhelper.NormalizeBrowserPath(resolved); err != nil {
				return "", BrowserStat{}, err
			}
			haveFinal = false
			continue
		}
		candidate := path.Join(resolved, part)
		if _, err := sandboxhelper.NormalizeBrowserPath(candidate); err != nil {
			return "", BrowserStat{}, err
		}
		st, err := statPath(candidate)
		if err != nil {
			return "", BrowserStat{}, err
		}
		if !st.IsSymlink {
			resolved = candidate
			final = st
			haveFinal = true
			continue
		}
		if st.LinkTarget == "" || strings.ContainsRune(st.LinkTarget, 0) {
			return "", BrowserStat{}, fmt.Errorf("%w: symlink target unavailable", execenv.ErrPathRefused)
		}
		hops++
		if hops > MaxSymlinkHops {
			return "", BrowserStat{}, fmt.Errorf("%w: too many symbolic links", execenv.ErrPathRefused)
		}
		targetParts := strings.Split(st.LinkTarget, "/")
		if strings.HasPrefix(st.LinkTarget, "/") {
			resolved = "/"
		}
		next := make([]string, 0, len(targetParts)+len(queue))
		next = append(next, targetParts...)
		next = append(next, queue...)
		queue = next
		haveFinal = false
	}
	if _, err := sandboxhelper.NormalizeBrowserPath(resolved); err != nil {
		return "", BrowserStat{}, err
	}
	if !haveFinal {
		st, err := statPath(resolved)
		if err != nil {
			return "", BrowserStat{}, err
		}
		final = st
	}
	return resolved, final, nil
}

// CollectHelperBrowserEntries converts mochy-helper ls entries into BrowseEntry
// values without extra stat RPCs for non-symlinks, while resolving symlinks
// and unconditionally filtering virtual filesystems (/proc, /sys, /dev).
func CollectHelperBrowserEntries(lsEntries []sandboxhelper.LSEntry, clean, resolved string, resolveSymlink func(string) (BrowserStat, error)) []execenv.BrowseEntry {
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
			if err != nil || (!st.IsDir && !st.IsRegular) {
				continue
			}
			entries = append(entries, execenv.BrowseEntry{
				Name:      e.Name,
				Path:      entryPath,
				IsDir:     st.IsDir,
				IsRegular: st.IsRegular,
				Size:      st.Size,
				ModTime:   st.ModTime,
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

// CollectBrowserEntries builds BrowseEntry values from child names while
// rejecting virtual filesystems before invoking resolve.
func CollectBrowserEntries(names []string, clean, resolved string, resolve func(string) (BrowserStat, error)) []execenv.BrowseEntry {
	entries := make([]execenv.BrowseEntry, 0, len(names))
	for _, name := range names {
		if name == "" || name == "." || name == ".." {
			continue
		}
		entryPath := sandboxhelper.JoinChild(clean, name)
		listed := sandboxhelper.JoinChild(resolved, name)
		if _, err := sandboxhelper.NormalizeBrowserPath(entryPath); err != nil {
			continue
		}
		if _, err := sandboxhelper.NormalizeBrowserPath(listed); err != nil {
			continue
		}
		st, err := resolve(listed)
		if err != nil || (!st.IsDir && !st.IsRegular) {
			continue
		}
		entries = append(entries, execenv.BrowseEntry{
			Name:      name,
			Path:      entryPath,
			IsDir:     st.IsDir,
			IsRegular: st.IsRegular,
			Size:      st.Size,
			ModTime:   st.ModTime,
		})
	}
	return entries
}
