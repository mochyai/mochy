package fstool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// ToolGlob is the name of the file name search tool.
const ToolGlob = domain.ToolGlob

func globDesc(hasSpace bool) string {
	spaceBullet := ""
	if hasSpace {
		spaceBullet = "\n- Supports File Space paths (e.g. path=\"space:/\" or \"space:/folder\") without starting a machine; prefer Tree to inspect folder hierarchy"
	}
	return `Fast file pattern matching tool that works with any codebase size.
- Supports glob patterns like "**/*.js" or "src/**/*.ts"` + spaceBullet + `
- Returns matching file paths sorted by modification time
- Use this tool when you need to find files by name patterns
- When you are doing an open ended search that may require multiple rounds of globbing and grepping, use the Agent tool instead`
}

var errPatternRequired = errors.New("pattern is required")

func globFiles(cloud toolbase.CloudSpace) toolrt.Tool {
	hasSpace := cloud != nil
	dirLead := "Directory in the active environment to search in."
	if hasSpace {
		dirLead = "Directory in the active environment or File Space (space:/) to search in."
	}
	pathDesc := dirLead + ` Omit to use the current working directory (do not pass "null" or "undefined").`
	return toolbase.NewOutcomeTool(
		toolbase.Info(ToolGlob, globDesc(hasSpace), map[string]*llm.ParameterInfo{
			"pattern": toolbase.Str("The glob pattern to match files against"),
			"path":    toolbase.Str(pathDesc),
		}, "pattern"),
		toolbase.Pure(toolbase.GroupFS, tool.Yes, tool.Needs{}),
		func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			text, disp, err := runGlob(ctx, cloud, sc, args)
			if disp == nil {
				return toolbase.DisplayOutcome(ctx, text, domain.DisplayKeyGlob, nil, err)
			}
			return toolbase.DisplayOutcome(ctx, text, domain.DisplayKeyGlob, *disp, err)
		},
	)
}

func runGlob(ctx context.Context, cloud toolbase.CloudSpace, sc toolrt.Scope, args string) (string, *domain.GlobDisplay, error) {
	var a domain.GlobArgs
	if err := toolbase.Decode(args, &a); err != nil {
		return "", nil, err
	}
	if a.Pattern == "" {
		return "", nil, errPatternRequired
	}
	perms := FSPerms(sc, cloud)
	if spaceGlob(a) {
		if cloud == nil {
			return "", nil, errCloudUnavailable
		}
		if !perms.AllowSpaceFS {
			return "", nil, errSpaceFSDenied
		}
		return globCloud(ctx, cloud, sc, a)
	}
	for _, p := range []string{a.Pattern, a.Path} {
		if _, err := worldPath(p); err != nil {
			return "", nil, err
		}
	}
	if !perms.AllowNativeFS {
		return "", nil, errNativeFSDenied
	}
	fsys, err := worldFS(sc)
	if err != nil {
		return "", nil, err
	}
	files, truncated, err := glob(ctx, fsys, toolbase.WorldKey(sc.World), sc.PathPolicy, a)
	if err != nil {
		return "", nil, err
	}
	disp := domain.NewGlobDisplay(files, truncated)
	return domain.GlobText(files, truncated), &disp, nil
}

// globHit is a matched file: its path relative to the world root and its
// modification time.
type globHit struct {
	rel   string
	mtime time.Time
}

// glob lists the regular files under the search directory that match,
// newest first (mtime descending), at most GlobMaxResults. It reads the World's
// file system only: no ignore files, hidden files included, symlinks not followed.
func glob(ctx context.Context, fsys execenv.FS, worldKey string, policy *toolrt.PathPolicy, a domain.GlobArgs) ([]string, bool, error) {
	dir, pattern := a.Path, a.Pattern
	if base, rel, ok := domain.AbsGlob(pattern); ok {
		// The pattern names its own search root; an explicit path must
		// still be a directory.
		if a.Path != "" {
			if _, err := searchRoot(ctx, fsys, a.Path); err != nil {
				return nil, false, err
			}
		}
		dir, pattern = base, rel
	}
	if dir == "" {
		dir = "."
	}
	m, err := domain.NewGlobMatcher(domain.ExpandBraces(pattern))
	if err != nil {
		return nil, false, fmt.Errorf("glob search failed: %w", err)
	}
	root, err := searchRoot(ctx, fsys, dir)
	if err != nil {
		return nil, false, err
	}
	if err := policy.CheckWorld(worldKey, toolrt.PathRead, root.Path); err != nil {
		return nil, false, err
	}
	// Empty compiled expressions (e.g. "/" or "{,}") match no regular files;
	// do not pass an empty MatchRegex to FS.Walk, which means "match everything".
	exprs := m.Exprs()
	if len(exprs) == 0 {
		return nil, false, nil
	}
	if len(exprs) > execenv.MaxWalkPatterns {
		exprs = []string{"(?:" + strings.Join(exprs, ")|(?:") + ")"}
	}
	res, err := fsys.Walk(ctx, root, execenv.WalkSpec{
		MatchRegex: exprs,
		MaxMatches: domain.GlobWalkLimit,
	})
	if err != nil {
		return nil, false, fmt.Errorf("glob search failed: %w", err)
	}
	hits := make([]globHit, 0, len(res.Entries))
	for _, e := range res.Entries {
		if policy.CheckWorld(worldKey, toolrt.PathRead, path.Join(root.Path, e.Rel)) != nil {
			continue
		}
		hits = append(hits, globHit{rel: e.Rel, mtime: e.ModTime})
	}
	slices.SortFunc(hits, func(x, y globHit) int {
		return cmp.Or(y.mtime.Compare(x.mtime), strings.Compare(x.rel, y.rel))
	})
	truncated := len(hits) > domain.GlobMaxResults || res.Truncated
	hits = hits[:min(len(hits), domain.GlobMaxResults)]
	files := make([]string, 0, len(hits))
	for _, h := range hits {
		files = append(files, path.Join(root.DisplayPath, h.rel))
	}
	return files, truncated, nil
}

// searchRoot is the directory dir, as the model named it, which a search
// starts in: it must exist and be a directory, and any other failure of
// asking is returned as it is.
func searchRoot(ctx context.Context, fsys execenv.FS, dir string) (execenv.Target, error) {
	dir, err := worldPath(dir)
	if err != nil {
		return execenv.Target{}, err
	}
	root, err := fsys.Resolve(ctx, dir)
	if err != nil {
		return execenv.Target{}, fmt.Errorf("glob search failed: %w", err)
	}
	info, err := fsys.Stat(ctx, root)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		cwd, err := fsys.Resolve(ctx, ".")
		if err != nil {
			return execenv.Target{}, err
		}
		//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
		return execenv.Target{}, fmt.Errorf("Directory does not exist: %s. Note: your current working directory is %s.", dir, cwd.Path)
	case err != nil:
		return execenv.Target{}, err
	case !info.IsDir:
		//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
		return execenv.Target{}, fmt.Errorf("Path is not a directory: %s", dir)
	}
	return root, nil
}

//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
var errGlobLimit = errors.New("File Space scan limit reached")

// cloudGlobMaxScan caps how many metadata entries one cloud Glob inspects
// across paginated Space.Walk calls before stopping early.
const cloudGlobMaxScan = 10_000

// parseCloudDir validates a cloud directory key ("", "/", or a clean relative
// prefix without dot segments or empty interior segments).
func parseCloudDir(key string) (filesdomain.Path, error) {
	return filesdomain.ParseDir(strings.TrimPrefix(key, "/"))
}

// checkCloudNotFile rejects a cloud path that names only a file (with no
// entries below it) when used as a search directory.
func checkCloudNotFile(ctx context.Context, space toolbase.CloudSpace, owner kernel.OwnerID, p filesdomain.Path, display string) error {
	if p.IsRoot() {
		return nil
	}
	var sawExact, sawChild bool
	err := space.Walk(ctx, owner, p, func(e filesdomain.EntryView) error {
		if e.Path == p {
			sawExact = true
			return nil
		}
		sawChild = true
		return errGlobLimit
	})
	if err != nil && !errors.Is(err, errGlobLimit) {
		return err
	}
	if sawExact && !sawChild {
		//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
		return fmt.Errorf("Path is not a directory: %s", display)
	}
	return nil
}

// spaceGlob reports whether a Glob searches the space: its pattern or its
// path is a space reference.
func spaceGlob(a domain.GlobArgs) bool {
	if _, ok := resourceuri.CutSpace(a.Pattern); ok {
		return true
	}
	ref, err := resourceuri.Parse(a.Path)
	return err == nil && ref.Kind == resourceuri.KindSpace
}

// spaceDir is the space directory a space reference names, as a search
// directory.
func spaceDir(raw string) (filesdomain.Path, error) {
	ref, err := resourceuri.Parse(raw)
	switch {
	case err != nil:
		return filesdomain.Path{}, err
	case ref.Kind != resourceuri.KindSpace:
		//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
		return filesdomain.Path{}, fmt.Errorf("A space:/ pattern searches File Space; the path must be a space:/ reference too, not %q", raw)
	}
	return parseCloudDir(ref.Path)
}

// globCloud matches files in the owner's space using bounded paginated
// metadata enumeration via Space.Walk (zero object-store GETs).
func globCloud(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, a domain.GlobArgs) (string, *domain.GlobDisplay, error) {
	if space == nil {
		return "", nil, errCloudUnavailable
	}
	dirKey, pattern, ok, err := domain.SpaceGlob(a.Pattern)
	if err != nil {
		return "", nil, fmt.Errorf("glob search failed: %w", err)
	}
	if ok && a.Path != "" {
		explicitDir, err := spaceDir(a.Path)
		if err != nil {
			return "", nil, fmt.Errorf("glob search failed: %w", err)
		}
		if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, explicitDir.String()); err != nil {
			return "", nil, err
		}
		if err := checkCloudNotFile(ctx, space, sc.Owner, explicitDir, a.Path); err != nil {
			return "", nil, err
		}
	}
	if !ok {
		ref, err := resourceuri.Parse(a.Path)
		if err != nil {
			return "", nil, err
		}
		if _, err := worldPath(a.Pattern); err != nil {
			return "", nil, err
		}
		dirKey, pattern = ref.Path, a.Pattern
	}
	dirPath, err := parseCloudDir(dirKey)
	if err != nil {
		return "", nil, fmt.Errorf("glob search failed: %w", err)
	}
	if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, dirPath.String()); err != nil {
		return "", nil, err
	}
	m, err := domain.NewGlobMatcher(domain.ExpandBraces(pattern))
	if err != nil {
		return "", nil, fmt.Errorf("glob search failed: %w", err)
	}
	if len(m.Exprs()) == 0 {
		disp := a.Path
		if disp == "" {
			disp = resourceuri.FormatSpace(dirPath.String())
		}
		if err := checkCloudNotFile(ctx, space, sc.Owner, dirPath, disp); err != nil {
			return "", nil, err
		}
		d := domain.NewGlobDisplay(nil, false)
		return domain.GlobText(nil, false), &d, nil
	}

	var (
		hits         []globHit
		scanned      int
		truncated    bool
		sawExactFile bool
		sawChild     bool
	)
	prefix := ""
	if !dirPath.IsRoot() {
		prefix = dirPath.String() + "/"
	}
	walkErr := space.Walk(ctx, sc.Owner, dirPath, func(e filesdomain.EntryView) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !dirPath.IsRoot() && e.Path == dirPath {
			sawExactFile = true
			return nil
		}
		sawChild = true
		scanned++
		if scanned > cloudGlobMaxScan {
			truncated = true
			return errGlobLimit
		}
		if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, e.Path.String()); err != nil {
			return nil
		}
		rel := e.Path.String()
		if prefix != "" {
			rel = strings.TrimPrefix(rel, prefix)
		}
		if m.Match(rel) {
			hits = append(hits, globHit{rel: e.Path.String(), mtime: e.Modified})
			if len(hits) > domain.GlobMaxResults {
				truncated = true
				return errGlobLimit
			}
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errGlobLimit) {
		return "", nil, fmt.Errorf("glob search failed: %w", walkErr)
	}
	if sawExactFile && !sawChild {
		disp := a.Path
		if disp == "" {
			disp = resourceuri.FormatSpace(dirPath.String())
		}
		//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
		return "", nil, fmt.Errorf("Path is not a directory: %s", disp)
	}
	slices.SortFunc(hits, func(x, y globHit) int {
		return cmp.Or(y.mtime.Compare(x.mtime), strings.Compare(x.rel, y.rel))
	})
	if len(hits) > domain.GlobMaxResults {
		truncated = true
		hits = hits[:domain.GlobMaxResults]
	}
	if len(hits) == 0 && truncated {
		d := domain.NewGlobDisplay(nil, true)
		return "No files found\n(Results are truncated after reaching the File Space scan limit. Consider using a more specific path or pattern.)", &d, nil
	}
	files := make([]string, 0, len(hits))
	for _, h := range hits {
		files = append(files, resourceuri.FormatSpace(h.rel))
	}
	d := domain.NewGlobDisplay(files, truncated)
	return domain.GlobText(files, truncated), &d, nil
}
