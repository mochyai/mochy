package domain

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Tree defaults and caps.
const (
	DefaultTreeDepth = 2
	MaxTreeDepth     = 5
	TreeMaxEntries   = 200
)

// TreeArgs are the model arguments to Tree.
type TreeArgs struct {
	Path          string `json:"path"`
	Depth         *int   `json:"depth"`
	IncludeHidden bool   `json:"include_hidden"`
}

// EffectiveDepth resolves the requested depth: nil defaults to
// DefaultTreeDepth, values below 1 are rejected, and values above MaxTreeDepth
// clamp to MaxTreeDepth.
func (a TreeArgs) EffectiveDepth() (int, error) {
	if a.Depth == nil {
		return DefaultTreeDepth, nil
	}
	if *a.Depth < 1 {
		return 0, errors.New("depth must be at least 1")
	}
	if *a.Depth > MaxTreeDepth {
		return MaxTreeDepth, nil
	}
	return *a.Depth, nil
}

// TreeNode is one node in a rendered directory tree.
type TreeNode struct {
	Name          string
	IsDir         bool
	Size          int64
	Children      []*TreeNode
	Omitted       int
	Unexpanded    bool
	ErrNote       string
	HiddenOmitted int
}

// FormatTreeWithDisplay renders root deterministically as an ASCII hierarchy
// capped at maxEntries displayed children while collecting structured
// TreeDisplay entries in the same sorted traversal.
func FormatTreeWithDisplay(rootLabel string, root *TreeNode, maxEntries int, truncated bool) (string, TreeDisplay) {
	var b strings.Builder
	b.WriteString(rootLabel)
	disp := TreeDisplay{
		Target:    rootLabel,
		Truncated: truncated,
	}
	if root == nil || len(root.Children) == 0 {
		if root != nil && root.HiddenOmitted > 0 {
			fmt.Fprintf(&b, "\n(no visible entries; %d hidden omitted — pass include_hidden=true to show)", root.HiddenOmitted)
		} else {
			b.WriteString("\n(empty directory)")
		}
		return b.String(), disp
	}
	if maxEntries <= 0 {
		maxEntries = TreeMaxEntries
	}
	printed := 0
	var entries []TreeEntry
	var render func(nodes []*TreeNode, omitted int, prefix, relDir string, depth int)
	render = func(nodes []*TreeNode, omitted int, prefix, relDir string, depth int) {
		sorted := slices.Clone(nodes)
		slices.SortFunc(sorted, func(a, b *TreeNode) int {
			return cmp.Compare(a.Name, b.Name)
		})
		for i, n := range sorted {
			if printed >= maxEntries {
				truncated = true
				return
			}
			printed++
			last := i == len(sorted)-1 && omitted == 0
			connector := "├── "
			nextPrefix := prefix + "│   "
			if last {
				connector = "└── "
				nextPrefix = prefix + "    "
			}
			b.WriteByte('\n')
			b.WriteString(prefix)
			b.WriteString(connector)
			b.WriteString(n.Name)
			rel := n.Name
			if relDir != "" {
				rel = relDir + "/" + n.Name
			}
			if n.IsDir {
				b.WriteByte('/')
				if n.ErrNote != "" {
					b.WriteString("  ")
					b.WriteString(n.ErrNote)
				} else if n.Unexpanded {
					b.WriteString("  (not expanded)")
				} else if len(n.Children) == 0 && n.Omitted == 0 && n.HiddenOmitted > 0 {
					fmt.Fprintf(&b, "  (no visible entries; %d hidden omitted — pass include_hidden=true to show)", n.HiddenOmitted)
				}
				entries = append(entries, TreeEntry{
					Name:  n.Name,
					Path:  rel + "/",
					IsDir: true,
					Depth: depth,
				})
				if len(n.Children) > 0 || n.Omitted > 0 {
					render(n.Children, n.Omitted, nextPrefix, rel, depth+1)
				}
			} else {
				sz := formatTreeSize(n.Size)
				b.WriteString("  (")
				b.WriteString(sz)
				b.WriteByte(')')
				entries = append(entries, TreeEntry{
					Name:  n.Name,
					Path:  rel,
					IsDir: false,
					Depth: depth,
					Size:  sz,
				})
			}
		}
		if omitted > 0 {
			truncated = true
			b.WriteByte('\n')
			b.WriteString(prefix)
			fmt.Fprintf(&b, "└── … (%d more entries)", omitted)
		}
	}
	render(root.Children, root.Omitted, "", "", 0)
	if truncated {
		b.WriteString("\n… (truncated; narrow path or lower depth)")
	}
	disp.Entries = entries
	disp.Total = printed
	disp.Truncated = truncated
	return b.String(), CapTreeDisplay(disp)
}

func formatTreeSize(n int64) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	case n < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
	default:
		return fmt.Sprintf("%.1f GB", float64(n)/(1024*1024*1024))
	}
}
