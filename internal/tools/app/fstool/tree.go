package fstool

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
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
		return "Render a directory hierarchy tree up to a bounded depth in the active environment or File Space (space:/). " +
			"Prefer this over Glob or shell ls/find when inspecting folder layout at a specific depth."
	}
	return "Render a directory hierarchy tree up to a bounded depth in the active environment. " +
		"Prefer this over Glob or shell ls/find when inspecting folder layout at a specific depth."
}

func treeParams(hasSpace bool) map[string]*llm.ParameterInfo {
	pathDesc := "Directory path in the active environment. Defaults to the current working directory."
	if hasSpace {
		pathDesc = `Directory path in the active environment, or a space:/ directory path in File Space (use "space:/" for the root). Defaults to the current working directory.`
	}
	return map[string]*llm.ParameterInfo{
		"path":  toolbase.Str(pathDesc),
		"depth": toolbase.Integer("Maximum directory depth to expand (1-5, default 2). Use 1 for a single-level directory listing."),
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
			return treeCloud(ctx, space, sc, a.Path, ref.Path, depth)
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
	return treeWorld(ctx, sc, a.Path, depth)
}

func treeWorld(ctx context.Context, sc toolrt.Scope, rawPath string, depth int) (string, *domain.TreeDisplay, error) {
	fsys := sc.World.FS()
	root, err := searchRoot(ctx, fsys, cmp.Or(rawPath, "."))
	if err != nil {
		return "", nil, err
	}
	wKey := toolbase.WorldKey(sc.World)
	if err := sc.PathPolicy.CheckWorld(wKey, toolrt.PathRead, root.Path); err != nil {
		return "", nil, err
	}
	tree := &domain.TreeNode{IsDir: true}
	var count int
	var truncated bool
	var walk func(dir execenv.Target, parent *domain.TreeNode, level int) error
	walk = func(dir execenv.Target, parent *domain.TreeNode, level int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := fsys.ReadDir(ctx, dir)
		if err != nil {
			if level == 1 {
				return err
			}
			return nil
		}
		slices.SortFunc(entries, func(a, b execenv.Info) int {
			return cmp.Compare(a.Name, b.Name)
		})
		for _, e := range entries {
			childPath := path.Join(dir.Path, e.Name)
			if sc.PathPolicy.CheckWorld(wKey, toolrt.PathRead, childPath) != nil {
				continue
			}
			if count >= domain.TreeMaxEntries {
				truncated = true
				return nil
			}
			count++
			node := &domain.TreeNode{Name: e.Name, IsDir: e.IsDir, Size: e.Size}
			parent.Children = append(parent.Children, node)
			if e.IsDir && level < depth {
				childTarget, rerr := fsys.Resolve(ctx, childPath)
				if rerr != nil {
					continue
				}
				if err := walk(childTarget, node, level+1); err != nil {
					return err
				}
			}
		}
		return nil
	}
	if err := walk(root, tree, 1); err != nil {
		return "", nil, err
	}
	label := cmp.Or(root.DisplayPath, ".")
	text, disp := domain.FormatTreeWithDisplay(label, tree, domain.TreeMaxEntries, truncated)
	return text, &disp, nil
}

func treeCloud(ctx context.Context, space toolbase.CloudSpace, sc toolrt.Scope, rawDisplay, refPath string, depth int) (string, *domain.TreeDisplay, error) {
	dirPath, err := parseCloudDir(refPath)
	if err != nil {
		return "", nil, fmt.Errorf("tree failed: %w", err)
	}
	if err := sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, dirPath.String()); err != nil {
		return "", nil, err
	}
	root := &domain.TreeNode{IsDir: true}
	dirIndex := map[string]*domain.TreeNode{"": root}
	ensureDir := func(parentKey, name string) *domain.TreeNode {
		key := name
		if parentKey != "" {
			key = parentKey + "/" + name
		}
		if existing, ok := dirIndex[key]; ok {
			return existing
		}
		parent := dirIndex[parentKey]
		node := &domain.TreeNode{Name: name, IsDir: true}
		parent.Children = append(parent.Children, node)
		dirIndex[key] = node
		return node
	}

	prefix := ""
	if !dirPath.IsRoot() {
		prefix = dirPath.String() + "/"
	}
	var (
		scanned      int
		truncated    bool
		sawExactFile bool
		sawChild     bool
	)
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
		if sc.PathPolicy.Check(toolrt.PathSpaceCloud, toolrt.PathRead, e.Path.String()) != nil {
			return nil
		}
		rel := e.Path.String()
		if prefix != "" {
			rel = strings.TrimPrefix(rel, prefix)
		}
		if rel == "" {
			return nil
		}
		segs := strings.Split(rel, "/")
		dirCount := len(segs) - 1
		if len(segs) > depth {
			dirCount = depth
		}
		parentKey := ""
		for _, seg := range segs[:dirCount] {
			ensureDir(parentKey, seg)
			if parentKey == "" {
				parentKey = seg
			} else {
				parentKey += "/" + seg
			}
		}
		if len(segs) <= depth {
			parent := dirIndex[parentKey]
			parent.Children = append(parent.Children, &domain.TreeNode{
				Name:  segs[len(segs)-1],
				IsDir: false,
				Size:  e.Size,
			})
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, errGlobLimit) {
		return "", nil, fmt.Errorf("tree failed: %w", walkErr)
	}
	if sawExactFile && !sawChild {
		//lint:ignore ST1005 model-facing guidance text, worded as the model reads it
		return "", nil, fmt.Errorf("Path is not a directory: %s", cmp.Or(rawDisplay, resourceuri.FormatSpace(dirPath.String())))
	}
	label := resourceuri.FormatSpace(dirPath.String())
	if !dirPath.IsRoot() && !strings.HasSuffix(label, "/") {
		label += "/"
	}
	text, disp := domain.FormatTreeWithDisplay(label, root, domain.TreeMaxEntries, truncated)
	return text, &disp, nil
}
