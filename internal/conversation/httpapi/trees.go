package httpapi

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

const maxMapPreviewRunes = 400

type refJSON struct {
	Branch kernel.BranchID `json:"branch"`
	Seq    kernel.Seq      `json:"seq"`
}

func refOf(r domain.NodeRef) refJSON { return refJSON{Branch: r.Branch, Seq: r.Seq} }

type branchJSON struct {
	ID        kernel.BranchID   `json:"id"`
	Parent    kernel.BranchID   `json:"parent,omitempty"`
	ForkAt    *refJSON          `json:"fork_at,omitempty"`
	Kind      domain.BranchKind `json:"kind"`
	Head      kernel.Seq        `json:"head"`
	Leaf      kernel.NodeID     `json:"leaf,omitempty"`
	Deleted   bool              `json:"deleted,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
}

type mapToolJSON struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Status    string `json:"status,omitempty"`
	HasImages bool   `json:"has_images,omitempty"`
}

type mapNodeJSON struct {
	No           int64              `json:"no"`
	ParentNo     int64              `json:"parent_no"`
	AnchorNo     int64              `json:"anchor_no,omitempty"`
	BranchID     kernel.BranchID    `json:"branch_id"`
	CreatedAt    string             `json:"created_at"`
	StartsBranch bool               `json:"starts_branch,omitempty"`
	HasSiblings  bool               `json:"has_siblings,omitempty"`
	UID          string             `json:"uid,omitempty"`
	Notice       bool               `json:"notice,omitempty"`
	Role         wire.Role          `json:"role"`
	Preview      string             `json:"preview,omitempty"`
	Truncated    bool               `json:"truncated,omitempty"`
	HasText      bool               `json:"has_text,omitempty"`
	HasImages    bool               `json:"has_images,omitempty"`
	HasReasoning bool               `json:"has_reasoning,omitempty"`
	Origin       wire.Origin        `json:"origin,omitzero"`
	Incomplete   bool               `json:"incomplete,omitempty"`
	Superseded   bool               `json:"superseded,omitempty"`
	ContinuesRun bool               `json:"continues_run,omitempty"`
	Timing       wire.ContentTiming `json:"timing,omitzero"`
	Tools        []mapToolJSON      `json:"tools,omitempty"`
}

type treeMapJSON struct {
	Tree     kernel.TreeID     `json:"tree"`
	Root     kernel.BranchID   `json:"root"`
	Branches []branchJSON      `json:"branches"`
	Leaves   []kernel.BranchID `json:"leaves"`
}

// treeMap serves GET /trees/{id}/map: every branch, deleted ones kept as
// the tombstones their children hang from, sorted by id. Passing ?view=nodes
// also resolves branch ids and includes a compact, blob-free node projection
// for the conversation map without loading full message bodies or signing images.
func (h *handler) treeMap(w http.ResponseWriter, r *http.Request) {
	o, ok := owner(w, r)
	if !ok {
		return
	}
	views := r.URL.Query()["view"]
	if len(views) > 1 {
		h.writeError(w, r, fmt.Errorf("%w: duplicate view parameter", errBadRequest))
		return
	}
	view := ""
	if len(views) == 1 {
		view = views[0]
	}
	if view != "" && view != "nodes" {
		h.writeError(w, r, fmt.Errorf("%w: view %q", errBadRequest, view))
		return
	}
	tree, err := kernel.ParseID[kernel.TreeID](r.PathValue("id"))
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	var (
		m    domain.TreeMap
		rows []domain.Row
	)
	err = h.reads.View(r.Context(), func(ctx context.Context, rd app.Reads) (err error) {
		if view == "nodes" {
			m, rows, err = app.NewReadTreeMapRows(rd.Trees(), rd.Branches()).Do(ctx, o, tree)
			return err
		}
		m, err = app.NewGetTreeMap(rd.Trees(), rd.Branches()).Do(ctx, o, tree)
		return err
	})
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	if err := h.requireVisibleTree(r.Context(), o, m.Tree); err != nil {
		h.writeError(w, r, err)
		return
	}
	out := treeMapJSON{Tree: m.Tree, Root: m.Root, Branches: []branchJSON{}, Leaves: m.Leaves()}
	for _, row := range m.Rows {
		b := branchJSON{ID: row.Branch, Parent: row.Parent, Kind: row.Kind, Head: row.Head,
			Leaf: row.Leaf, Deleted: row.Deleted, CreatedAt: row.CreatedAt}
		if row.Parent != "" {
			at := refOf(row.ForkAt)
			b.ForkAt = &at
		}
		out.Branches = append(out.Branches, b)
	}
	slices.SortFunc(out.Branches, func(a, b branchJSON) int { return cmp.Compare(a.ID, b.ID) })
	if out.Leaves == nil {
		out.Leaves = []kernel.BranchID{}
	}
	if view == "nodes" {
		// Encode explicit "nodes":[] even for empty trees so clients can distinguish
		// a server that supports ?view=nodes from an older server that ignores it.
		type treeMapWithNodesJSON struct {
			Tree     kernel.TreeID     `json:"tree"`
			Root     kernel.BranchID   `json:"root"`
			Branches []branchJSON      `json:"branches"`
			Leaves   []kernel.BranchID `json:"leaves"`
			Nodes    []mapNodeJSON     `json:"nodes"`
		}
		writeJSON(w, http.StatusOK, treeMapWithNodesJSON{
			Tree:     out.Tree,
			Root:     out.Root,
			Branches: out.Branches,
			Leaves:   out.Leaves,
			Nodes:    projectMapNodes(rows),
		})
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// projectMapNodes builds the compact conversation-map projection from visible
// tree rows in ascending No order: injection nodes are skipped fail-closed,
// tool-result rows fold along ParentNo into their owning assistant node's
// Tools and AnchorNo, projected StartsBranch/HasSiblings reflect the projected
// parent/child graph, and text is bounded to maxMapPreviewRunes while HasText
// reflects the full content.
func projectMapNodes(rows []domain.Row) []mapNodeJSON {
	out := make([]mapNodeJSON, 0, len(rows))
	visibleAncestor := make(map[int64]int64, len(rows))
	idxByNo := make(map[int64]int, len(rows))

	for _, row := range rows {
		n := row.Node
		if n.Role == wire.RoleInjection {
			visibleAncestor[row.No] = visibleAncestor[row.ParentNo]
			continue
		}
		if n.Role == wire.RoleTool {
			ownerNo := visibleAncestor[row.ParentNo]
			visibleAncestor[row.No] = ownerNo
			if ownerIdx, ok := idxByNo[ownerNo]; ok {
				owner := &out[ownerIdx]
				if owner.Role == wire.RoleAssistant {
					if res, hasRes := n.Result(); hasRes && res.CallID != "" {
						toolHasImg := hasImagePart(n.Parts)
						for i := range owner.Tools {
							if owner.Tools[i].ID == res.CallID {
								if row.No > owner.AnchorNo {
									owner.AnchorNo = row.No
								}
								if res.Status != "" && res.Status != wire.ToolOK {
									owner.Tools[i].Status = "error"
								}
								if toolHasImg {
									owner.Tools[i].HasImages = true
								}
								break
							}
						}
					}
				}
			}
			continue
		}

		parentNo := visibleAncestor[row.ParentNo]
		visibleAncestor[row.No] = row.No
		view := viewOf(n)
		fullText := extractMapText(n)
		preview, truncated := truncateRunes(fullText, maxMapPreviewRunes)

		var tools []mapToolJSON
		hasImages := false
		hasReasoning := false
		for _, p := range n.Parts {
			switch pt := p.(type) {
			case wire.Image:
				hasImages = true
			case wire.Reasoning:
				if pt.Text != "" {
					hasReasoning = true
				}
			case wire.ToolCall:
				if n.Role == wire.RoleAssistant && pt.CallID != "" {
					tools = append(tools, mapToolJSON{ID: pt.CallID, Name: pt.Name})
				}
			}
		}

		idxByNo[row.No] = len(out)
		out = append(out, mapNodeJSON{
			No:           row.No,
			ParentNo:     parentNo,
			BranchID:     row.Branch,
			CreatedAt:    formatRowTime(row.At),
			UID:          view.UID,
			Notice:       view.Notice,
			Role:         n.Role,
			Preview:      preview,
			Truncated:    truncated,
			HasText:      hasVisibleMapText(fullText),
			HasImages:    hasImages,
			HasReasoning: hasReasoning,
			Origin:       n.Origin,
			Incomplete:   n.Incomplete,
			Superseded:   n.Superseded,
			ContinuesRun: n.ContinuesRun,
			Timing:       n.Timing,
			Tools:        tools,
		})
	}

	type siblingKey struct {
		parent int64
		role   wire.Role
	}
	childCount := make(map[int64]int, len(out))
	roleCount := make(map[siblingKey]int, len(out))
	for i := range out {
		childCount[out[i].ParentNo]++
		roleCount[siblingKey{out[i].ParentNo, out[i].Role}]++
	}
	for i := range out {
		if childCount[out[i].ParentNo] > 1 {
			out[i].StartsBranch = true
			out[i].HasSiblings = roleCount[siblingKey{out[i].ParentNo, out[i].Role}] > 1
		}
	}
	return out
}

func hasVisibleMapText(s string) bool {
	return strings.TrimFunc(s, func(r rune) bool {
		return (unicode.IsSpace(r) && r != '\u0085') || r == '\uFEFF'
	}) != ""
}

func hasImagePart(parts wire.Parts) bool {
	for _, p := range parts {
		if _, ok := p.(wire.Image); ok {
			return true
		}
	}
	return false
}

func extractMapText(n wire.Node) string {
	if n.Role == wire.RoleUser && len(n.Display) > 0 {
		var disp struct {
			SessionMessage *struct {
				FromSessionID string `json:"from_session_id"`
				Message       string `json:"message"`
			} `json:"session_message"`
		}
		if json.Unmarshal(n.Display, &disp) == nil && disp.SessionMessage != nil && disp.SessionMessage.FromSessionID != "" {
			return disp.SessionMessage.Message
		}
	}
	var b strings.Builder
	for _, p := range n.Parts {
		if t, ok := p.(wire.Text); ok {
			b.WriteString(t.Text)
		}
	}
	return b.String()
}

func truncateRunes(s string, maxRunes int) (string, bool) {
	if maxRunes <= 0 || len(s) <= maxRunes {
		return s, false
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i], true
		}
		count++
	}
	return s, false
}
