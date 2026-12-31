package fstool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// ToolTree is the name of the directory hierarchy listing tool.
const ToolTree = domain.ToolTree

func treeDesc(hasSpace bool) string {
	if hasSpace {
		return "Render a directory hierarchy tree up to a bounded depth in the active environment or File Space (space:/)."
	}
	return "Render a directory hierarchy tree up to a bounded depth in the active environment."
}

func treeParams(hasSpace bool) map[string]*llm.ParameterInfo {
	pathDesc := "Directory path in the active environment. Defaults to the current working directory."
	if hasSpace {
		pathDesc = `Directory path in the active environment, or a space:/ directory path in File Space (use "space:/" for the root). Defaults to the current working directory.`
	}
	return map[string]*llm.ParameterInfo{
		"path":           toolbase.Str(pathDesc),
		"depth":          toolbase.Integer("Maximum directory depth to expand (1-5, default 2). Use 1 for a single-level directory listing."),
		"include_hidden": toolbase.Boolean("Include hidden entries whose names start with '.' (default false)."),
	}
}

func treeTool(space toolbase.CloudSpace) toolrt.Tool {
	return toolbase.NewOutcomeTool(
		toolbase.Info(ToolTree, treeDesc(space != nil), treeParams(space != nil)),
		tool.Traits{
			Idempotent:     tool.Yes,
			Yieldable:      tool.No,
			ConcurrentSafe: tool.Yes,
			NoSpill:        true,
			Group:          toolbase.GroupFS,
		},
		func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			text, disp, err := runTree(ctx, space, sc, args)
			if disp == nil {
				return toolbase.DisplayOutcome(ctx, text, domain.DisplayKeyTree, nil, err)
			}
			return toolbase.DisplayOutcome(ctx, text, domain.DisplayKeyTree, *disp, err)
		},
	)
}

func runTree(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, args string) (string, *domain.TreeDisplay, error) {
	var a domain.TreeArgs
	if err := toolbase.Decode(args, &a); err != nil {
		return "", nil, err
	}
	depth, err := a.EffectiveDepth()
	if err != nil {
		return "", nil, err
	}
	perms := FSPerms(sc, space)
	if a.Path != "" {
		ref, err := resourceuri.Parse(a.Path)
		if err != nil {
			return "", nil, err
		}
		switch ref.Kind {
		case resourceuri.KindAttachment:
			//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
			return "", nil, errors.New("Tree lists directories, not attachment:/ references; use Read to inspect an attachment")
		case resourceuri.KindSpace:
			if space == nil {
				return "", nil, errCloudUnavailable
			}
			if !perms.AllowSpaceFS {
				return "", nil, errSpaceFSDenied
			}
			return treeCloud(ctx, space, sc, a.Path, ref.Path, depth, a.IncludeHidden)
		}
	}
	if !perms.AllowNativeFS {
		return "", nil, errNativeFSDenied
	}
	if !sc.PathPolicy.AllowsSpace(toolrt.PathSpaceWorld) {
		return "", nil, fmt.Errorf("%w: environment path access denied by run policy", toolrt.ErrPathDenied)
	}
	if !toolbase.HasWorld(sc.World) {
		return "", nil, domain.ErrNeedsWorld
	}
	return treeWorld(ctx, sc, a.Path, depth, a.IncludeHidden)
}

type treeChild struct {
	name  string
	isDir bool
	size  int64
	key   string
}

type treeDirLister func(ctx context.Context, key string, level int) ([]treeChild, error)

// collectTree traverses a directory tree shallow-first up to depth, allocating
// the TreeMaxEntries budget level-by-level in round-robin across sibling
// directories (prioritizing subdirectories ahead of files under budget pressure)
// so one large directory cannot starve its siblings.
func collectTree(ctx context.Context, rootKey string, depth int, includeHidden bool, listDir treeDirLister) (*domain.TreeNode, bool, error) {
	type openDir struct {
		node *domain.TreeNode
		key  string
	}
	type dirQueue struct {
		node    *domain.TreeNode
		dirs    []treeChild
		dirIdx  int
		files   []treeChild
		fileIdx int
	}

	root := &domain.TreeNode{IsDir: true}
	frontier := []openDir{{node: root, key: rootKey}}
	admitted := 0
	truncated := false

	for level := 1; level <= depth && len(frontier) > 0; level++ {
		if admitted >= domain.TreeMaxEntries {
			for _, d := range frontier {
				d.node.Unexpanded = true
			}
			truncated = true
			break
		}
		queues := make([]dirQueue, 0, len(frontier))
		for _, d := range frontier {
			if err := ctx.Err(); err != nil {
				return nil, false, err
			}
			raw, err := listDir(ctx, d.key, level)
			if err != nil {
				if level == 1 || ctx.Err() != nil {
					return nil, false, err
				}
				d.node.ErrNote = "(unreadable)"
				continue
			}
			var dirs, files []treeChild
			for _, e := range raw {
				if !includeHidden && strings.HasPrefix(e.name, ".") {
					d.node.HiddenOmitted++
					continue
				}
				if e.isDir {
					dirs = append(dirs, e)
				} else {
					files = append(files, e)
				}
			}
			slices.SortFunc(dirs, func(a, b treeChild) int { return cmp.Compare(a.name, b.name) })
			slices.SortFunc(files, func(a, b treeChild) int { return cmp.Compare(a.name, b.name) })
			if len(dirs) > 0 || len(files) > 0 {
				queues = append(queues, dirQueue{node: d.node, dirs: dirs, files: files})
			}
		}

		var nextFrontier []openDir
		admitRoundRobin := func(pick func(*dirQueue) (treeChild, bool)) {
			for admitted < domain.TreeMaxEntries {
				progressed := false
				for i := range queues {
					if admitted >= domain.TreeMaxEntries {
						break
					}
					e, ok := pick(&queues[i])
					if !ok {
						continue
					}
					admitted++
					progressed = true
					child := &domain.TreeNode{Name: e.name, IsDir: e.isDir, Size: e.size}
					queues[i].node.Children = append(queues[i].node.Children, child)
					if e.isDir {
						nextFrontier = append(nextFrontier, openDir{node: child, key: e.key})
					}
				}
				if !progressed {
					break
				}
			}
		}
		// Prioritize subdirectories across all sibling directories at this level
		// before admitting files, so files in one directory never crowd out a
		// sibling's subdirectory under budget pressure.
		admitRoundRobin(func(q *dirQueue) (treeChild, bool) {
			if q.dirIdx >= len(q.dirs) {
				return treeChild{}, false
			}
			e := q.dirs[q.dirIdx]
			q.dirIdx++
			return e, true
		})
		admitRoundRobin(func(q *dirQueue) (treeChild, bool) {
			if q.fileIdx >= len(q.files) {
				return treeChild{}, false
			}
			e := q.files[q.fileIdx]
			q.fileIdx++
			return e, true
		})
		for i := range queues {
			rem := (len(queues[i].dirs) - queues[i].dirIdx) + (len(queues[i].files) - queues[i].fileIdx)
			if rem > 0 {
				queues[i].node.Omitted = rem
				truncated = true
			}
		}
		slices.SortFunc(nextFrontier, func(a, b openDir) int { return cmp.Compare(a.key, b.key) })
		frontier = nextFrontier
	}
	return root, truncated, nil
}

func treeWorld(ctx context.Context, sc toolrt.Scope, rawPath string, depth int, includeHidden bool) (string, *domain.TreeDisplay, error) {
	fsys := sc.World.FS()
	root, err := searchRoot(ctx, fsys, cmp.Or(rawPath, "."))
	if err != nil {
		return "", nil, err
	}
	wKey := toolbase.WorldKey(sc.World)
	if err := sc.PathPolicy.CheckWorld(wKey, toolrt.PathRead, root.Path); err != nil {
		return "", nil, err
	}
	tree, truncated, err := collectTree(ctx, root.Path, depth, includeHidden, func(ctx context.Context, dirPath string, level int) ([]treeChild, error) {
		target := root
		if level > 1 {
			resolved, rerr := fsys.Resolve(ctx, dirPath)
			if rerr != nil {
				return nil, rerr
			}
			target = resolved
		}
		entries, rerr := fsys.ReadDir(ctx, target)
		if rerr != nil {
			return nil, rerr
		}
		out := make([]treeChild, 0, len(entries))
		for _, e := range entries {
			childPath := path.Join(target.Path, e.Name)
			if sc.PathPolicy.CheckWorld(wKey, toolrt.PathRead, childPath) != nil {
				continue
			}
			out = append(out, treeChild{name: e.Name, isDir: e.IsDir, size: e.Size, key: childPath})
		}
		return out, nil
	})
	if err != nil {
		return "", nil, err
	}
	label := cmp.Or(root.DisplayPath, ".")
	text, disp := domain.FormatTreeWithDisplay(label, tree, domain.TreeMaxEntries, truncated)
	return text, &disp, nil
}

func treeCloud(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, rawDisplay, refPath string, depth int, includeHidden bool) (string, *domain.TreeDisplay, error) {
	dirPath, err := parseCloudDir(refPath)
	if err != nil {
		return "", nil, fmt.Errorf("tree failed: %w", err)
	}
	if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, dirPath.String()); err != nil {
		return "", nil, err
	}
	tree, truncated, err := collectTree(ctx, dirPath.String(), depth, includeHidden, func(ctx context.Context, key string, level int) ([]treeChild, error) {
		curDir, perr := parseCloudDir(key)
		if perr != nil {
			return nil, fmt.Errorf("tree failed: %w", perr)
		}
		browsed, berr := space.Browse(ctx, sc.Owner, curDir, "")
		if berr != nil {
			return nil, fmt.Errorf("tree failed: %w", berr)
		}
		if level == 1 && !curDir.IsRoot() && len(browsed.Dirs) == 0 && len(browsed.Entries) == 0 {
			if _, serr := space.Stat(ctx, sc.Owner, curDir); serr == nil {
				//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
				return nil, fmt.Errorf("Path is not a directory: %s", cmp.Or(rawDisplay, resourceuri.FormatSpace(curDir.String())))
			} else if !errors.Is(serr, filesdomain.ErrNotFound) {
				return nil, fmt.Errorf("tree failed: %w", serr)
			}
		}
		out := make([]treeChild, 0, len(browsed.Dirs)+len(browsed.Entries))
		for _, d := range browsed.Dirs {
			if sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, d.String()) != nil {
				continue
			}
			out = append(out, treeChild{name: d.Base(), isDir: true, key: d.String()})
		}
		for _, e := range browsed.Entries {
			if sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, e.Path.String()) != nil {
				continue
			}
			out = append(out, treeChild{name: e.Path.Base(), isDir: false, size: e.Size, key: e.Path.String()})
		}
		return out, nil
	})
	if err != nil {
		return "", nil, err
	}
	label := resourceuri.FormatSpace(dirPath.String())
	if !dirPath.IsRoot() && !strings.HasSuffix(label, "/") {
		label += "/"
	}
	text, disp := domain.FormatTreeWithDisplay(label, tree, domain.TreeMaxEntries, truncated)
	return text, &disp, nil
}
