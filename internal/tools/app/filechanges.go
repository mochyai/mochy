package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Bounds of a change check: it looks at a few recently used files only,
// and leaves large files to the next explicit operation.
const (
	checkedFiles   = 3
	maxCheckedSize = 256 << 10
	checkTimeout   = 2 * time.Second
)

const (
	textReverted   = "File content returned to the version from the last Read or successful write."
	textSupersedes = "\nThis supersedes the previous file change notice for this file."
)

// CheckFileChanges compares the newest visible state of the most recently
// used files with their current versions and returns a notice for each
// change not yet reported against that state. It never fails: a world or
// file it cannot reach is skipped. Notices inform; they never authorise a
// write, and no baseline changes.
func (c *Catalog) CheckFileChanges(ctx context.Context, owner kernel.OwnerID, files *tool.FileContext) []tool.FileNotice {
	if files == nil || c.worlds == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	open := c.worlds.Open
	if c.resolve != nil {
		ctx = c.resolve.ForListing(ctx, owner)
		open = func(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
			return c.resolve.OpenForOwner(ctx, owner, ref)
		}
	}
	var notices []tool.FileNotice
	for _, s := range latestStates(files.States) {
		if ctx.Err() != nil {
			break
		}
		v, ok := currentVersion(ctx, s, open)
		if !ok {
			continue
		}
		last := lastNotified(files.Notices, s)
		if v == last {
			continue
		}
		text := domain.FileChangedNote + " " + domain.ChangesNotShown
		if v == s.Version {
			text = textReverted
		}
		if last != s.Version {
			text += textSupersedes
		}
		notices = append(notices, tool.FileNotice{World: s.World, Path: s.Path, Baseline: s.Version,
			Version: v, Text: s.Path + ": " + text, Source: s.Source})
	}
	return notices
}

// latestStates is the newest state of each file, newest first, without
// voided ones or files of an unaddressable world, at most checkedFiles.
func latestStates(states []tool.FileState) []tool.FileState {
	seen := map[[2]string]bool{}
	var out []tool.FileState
	for i := len(states) - 1; i >= 0 && len(out) < checkedFiles; i-- {
		s := states[i]
		k := [2]string{s.World, domain.CleanPath(s.Path)}
		if seen[k] {
			continue
		}
		seen[k] = true
		if !s.Invalid && s.World != "" {
			out = append(out, s)
		}
	}
	return out
}

// lastNotified is the version last reported against s, or s's own.
func lastNotified(notices []tool.FileNotice, s tool.FileState) string {
	v := s.Version
	for _, n := range notices {
		if n.World == s.World && domain.CleanPath(n.Path) == domain.CleanPath(s.Path) &&
			n.Baseline == s.Version && n.Source == s.Source {
			v = n.Version
		}
	}
	return v
}

// currentVersion stats the file of s in its world.
func currentVersion(ctx context.Context, s tool.FileState, open func(context.Context, execenv.Ref) (execenv.World, error)) (string, bool) {
	if toolbase.IsCloudWorld(s.World) {
		return "", false
	}
	ref, ok := toolbase.RefOf(s.World)
	if !ok {
		return "", false
	}
	w, err := open(ctx, ref)
	if err != nil {
		return "", false
	}
	fsys := w.FS()
	t, err := fsys.Resolve(ctx, s.Path)
	if err != nil {
		return "", false
	}
	info, err := fsys.Stat(ctx, t)
	if err != nil || info.IsDir || info.Size > maxCheckedSize || info.Version == "" {
		return "", false
	}
	return string(info.Version), true
}
