package data

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"sort"
	"strings"

	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/domain"
)

const maxSeedFileBytes = 2 * 1024 * 1024

// LocalSeedSource reads legacy Markdown memory files from a desktop host
// directory strictly read-only during one-time upgrade seeding. It confines
// all reads via os.OpenRoot, verifies manifest ownership when a mirror
// manifest is present, never follows symlinks or opens non-regular files,
// propagates walk/stat/read errors so seeding never silently drops unreadable
// files, and never creates or modifies Dir.
type LocalSeedSource struct {
	Dir       string
	InstallID string
}

var _ app.SeedSource = LocalSeedSource{}

func (s LocalSeedSource) ReadAll(ctx context.Context, o kernel.OwnerID) ([]app.SeedFile, error) {
	if s.Dir == "" {
		return nil, nil
	}
	if err := verifyNoSymlinkAncestors(s.Dir); err != nil {
		return nil, err
	}
	info, err := os.Lstat(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, wrap("stat seed dir", err)
	}
	if info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return nil, fmt.Errorf("memory: seed root %q is not a real directory", s.Dir)
	}
	root, err := os.OpenRoot(s.Dir)
	if err != nil {
		return nil, wrap("open seed root", err)
	}
	defer root.Close()

	// Enforce the exact same manifest ownership check as DirMirror before
	// importing any file so another installation/owner/scope can never seed
	// from an already-managed mirror directory.
	if rawManifest, merr := readRegularFromRoot(root, mirrorManifestFile); merr == nil {
		if _, verr := validateMirrorManifest(rawManifest, s.Dir, s.InstallID, o, domain.DefaultScopeID); verr != nil {
			return nil, verr
		}
	} else if !errors.Is(merr, fs.ErrNotExist) {
		return nil, wrap("read seed manifest", merr)
	}

	var out []app.SeedFile
	err = fs.WalkDir(root.FS(), ".", func(rel string, d fs.DirEntry, werr error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if werr != nil {
			return werr
		}
		if rel == "." {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), ".") {
				return fs.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), ".") || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		if domain.ValidateRelPath(rel) != nil {
			return nil
		}
		fi, ierr := root.Lstat(rel)
		if ierr != nil {
			return ierr
		}
		if fi.Mode()&fs.ModeSymlink != 0 || !fi.Mode().IsRegular() {
			return nil
		}
		if fi.Size() > maxSeedFileBytes {
			return fmt.Errorf("memory: legacy seed file %q exceeds %d bytes", rel, maxSeedFileBytes)
		}
		raw, rerr := readRegularFromRoot(root, rel)
		if rerr != nil {
			return rerr
		}
		if len(raw) > maxSeedFileBytes {
			return fmt.Errorf("memory: legacy seed file %q exceeds %d bytes", rel, maxSeedFileBytes)
		}
		out = append(out, app.SeedFile{
			RelPath: rel,
			Data:    raw,
			ModTime: fi.ModTime().UTC(),
		})
		return nil
	})
	if err != nil {
		return nil, wrap("walk seed dir", err)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	return out, nil
}

// SpaceSeedSource reads legacy Markdown memory files from the owner's Cloud
// Space (.agents/memories/) strictly read-only during one-time upgrade seeding.
type SpaceSeedSource struct {
	Space *filesapp.Space
}

var _ app.SeedSource = SpaceSeedSource{}

func (s SpaceSeedSource) ReadAll(ctx context.Context, o kernel.OwnerID) ([]app.SeedFile, error) {
	if s.Space == nil {
		return nil, nil
	}
	prefix, err := filesdomain.ParseDir(domain.CloudRoot)
	if err != nil {
		return nil, wrap("parse cloud seed dir", err)
	}
	var paths []filesdomain.EntryView
	if err := s.Space.Walk(ctx, o, prefix, func(e filesdomain.EntryView) error {
		if !strings.HasSuffix(e.Path.String(), ".md") {
			return nil
		}
		if e.Size > maxSeedFileBytes {
			return fmt.Errorf("memory: legacy cloud seed file %q exceeds %d bytes", e.Path.String(), maxSeedFileBytes)
		}
		paths = append(paths, e)
		return nil
	}); err != nil {
		if errors.Is(err, filesdomain.ErrNotFound) {
			return nil, nil
		}
		return nil, wrap("walk cloud seed root", err)
	}
	rootPrefix := domain.CloudRoot + "/"
	out := make([]app.SeedFile, 0, len(paths))
	for _, ev := range paths {
		rel, ok := strings.CutPrefix(ev.Path.String(), rootPrefix)
		if !ok || domain.ValidateRelPath(rel) != nil {
			continue
		}
		_, rc, err := s.Space.Read(ctx, o, ev.Path, 0, filesapp.WholeFile)
		if errors.Is(err, filesdomain.ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, wrap("read cloud seed file", err)
		}
		raw, rerr := io.ReadAll(io.LimitReader(rc, maxSeedFileBytes+1))
		_ = rc.Close()
		if rerr != nil {
			return nil, wrap("read cloud seed body", rerr)
		}
		if len(raw) > maxSeedFileBytes {
			return nil, fmt.Errorf("memory: legacy cloud seed file %q exceeds %d bytes", rel, maxSeedFileBytes)
		}
		out = append(out, app.SeedFile{
			RelPath: rel,
			Data:    raw,
			ModTime: ev.Modified.UTC(),
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RelPath < out[j].RelPath })
	return out, nil
}
