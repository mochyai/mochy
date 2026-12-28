package domain

import (
	"fmt"
	"slices"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// SkillUpdateNotice is a mid-conversation ContextDelta on the branch path that
// added, updated, or removed skills, projected for display as a system notice.
// AfterNo is the No of the nearest preceding visible non-tool message row on
// the path (0 when none precedes it).
type SkillUpdateNotice struct {
	ID      string
	AfterNo int64
	At      time.Time
	Added   []string
	Updated []string
	Removed []string
	Text    string
}

// History is one branch's whole visible path, ancestors included, in path
// order, with the sibling options computed over the tree. ContextStart is
// the No of the first row after the branch's segment in effect, the first
// message the model still sees raw (old ContextStart); 0 when there is
// none. ContextSummary is the raw summary of that active segment, empty when
// ContextStart is 0. InstructionsHash is the hex sha256 of the effective system
// instructions folded from the latest ContextEpoch and subsequent
// ContextDelta entries on the path, or empty when the branch has no Epoch.
// EpochHasMemory is true when that active ContextEpoch holds non-empty memory
// fragments (which agent runs include and chat runs omit in the head snapshot).
type History struct {
	Rows             []Row
	ContextStart     int64
	ContextSummary   string
	InstructionsHash string
	EpochHasMemory   bool
	ContextNotices   []SkillUpdateNotice
}

// UsageSummary aggregates assistant token usage across visible rows strictly
// before a bottom-anchored tail window.
type UsageSummary struct {
	BeforeNo        int64
	Input           int64
	Output          int64
	CacheRead       int64
	GeneratedImages int
	Rounds          int
}

// AncestorNode is a visible ancestor node fetched by ID for cross-page
// attachment or origin resolution, carrying its physical Ref for path order
// and originating-branch revocation checks.
type AncestorNode struct {
	Ref  NodeRef
	Node wire.Node
}

// BranchPathSkeleton computes b's authorized path and every visible row
// skeleton on that path (excluding RoleInjection, with No, ParentNo, Ref,
// Branch, Role, Siblings, and StartsBranch) from the tree map and node index
// without reading any log body. Direct delegate branch reads add b to live so
// both BranchHistory and ReadBranchWindow resolve delegate branches identically.
func BranchPathSkeleton(m TreeMap, idx []IndexNode, b kernel.BranchID) (Path, []Row, error) {
	r, ok := m.Rows[b]
	if !ok || r.Deleted {
		return nil, nil, ErrBranchDeleted
	}
	live := m.liveUsers()
	if !slices.Contains(live, b) {
		live = append(live, b)
		slices.Sort(live)
	}
	x, err := newLiveTree(m, live)
	if err != nil {
		return nil, nil, err
	}
	x.index(idx)
	path := x.paths[b]
	var rows []Row
	for _, row := range x.rows() {
		if _, on := path.Ord(row.Ref); on {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, c Row) int {
		oa, _ := path.Ord(a.Ref)
		oc, _ := path.Ord(c.Ref)
		return oa.Compare(oc)
	})
	return path, rows, nil
}

// ResolveContextStart returns the index in path-ordered rows of the first
// visible row strictly after seg.UpTo, or (-1, false) when seg is nil, its
// UpTo is not on path, or no visible row follows it.
func ResolveContextStart(path Path, rows []Row, seg *wire.Segment) (int, bool) {
	if seg == nil {
		return -1, false
	}
	upTo, ok := path.Ord(seg.UpTo)
	if !ok {
		return -1, false
	}
	for i, row := range rows {
		if o, _ := path.Ord(row.Ref); o.Compare(upTo) > 0 {
			return i, true
		}
	}
	return -1, false
}

// FillWindow populates Node and At on each row in window from bodies; any
// indexed row missing from bodies is reported as wire.ErrMalformedEntry.
func FillWindow(window []Row, bodies map[NodeRef]LogEntry) error {
	for i := range window {
		le, ok := bodies[window[i].Ref]
		if !ok {
			return fmt.Errorf("%w: indexed node %s:%d is not in its log", wire.ErrMalformedEntry, window[i].Ref.Branch, window[i].Ref.Seq)
		}
		e, err := wire.Upcast(le.Raw)
		if err != nil {
			return err
		}
		n, ok := e.(wire.Node)
		if !ok {
			return fmt.Errorf("%w: indexed node %s:%d is %T, not a node", wire.ErrMalformedEntry, window[i].Ref.Branch, window[i].Ref.Seq, e)
		}
		window[i].Node, window[i].At = n, le.At
	}
	return nil
}

// BranchHistory is the history of b. logs[p] holds, for each prefix p of
// b's path, p's entries from seq 1 through the prefix's UpTo; idx is the
// node index of the tree. Only the path's bodies are read: the siblings
// come from the index. A delegate branch reads as part of the tree for
// itself. A missing or deleted b is ErrBranchDeleted.
func BranchHistory(m TreeMap, logs map[kernel.BranchID][]LogEntry, idx []IndexNode, b kernel.BranchID) (History, error) {
	path, rows, err := BranchPathSkeleton(m, idx, b)
	if err != nil {
		return History{}, err
	}
	bodies := map[NodeRef]bodyNode{}
	var (
		hasEpoch       bool
		instrHash      string
		epochHasMemory bool
		seg            *wire.Segment
		lastAnchorNo   int64
		notices        []SkillUpdateNotice
	)
	for i, pr := range path {
		es := logs[pr.Branch]
		if kernel.Seq(len(es)) < pr.UpTo {
			return History{}, fmt.Errorf("%w: %s has %d entries, want %d", wire.ErrMalformedEntry, pr.Branch, len(es), pr.UpTo)
		}
		for _, le := range es[:pr.UpTo] {
			e, err := wire.Upcast(le.Raw)
			if err != nil {
				return History{}, err
			}
			ref := NodeRef{Branch: pr.Branch, Seq: le.Seq}
			switch e := e.(type) {
			case wire.Node:
				bodies[ref] = bodyNode{no: le.No, at: le.At, node: e}
				if wire.IsNoticeAnchor(e.Role) {
					lastAnchorNo = le.No
				}
				if e.Superseded {
					continue
				}
			case wire.Segment:
				if i == len(path)-1 {
					seg = &e
				}
				continue
			}
			if ep, isEpoch := wire.ContextEpochOf(e); isEpoch {
				hasEpoch = true
				instrHash, _ = wire.EntryInstructionsHash(e)
				epochHasMemory = wire.EpochHasMemory(ep)
			} else if hasEpoch {
				if h, set := wire.EntryInstructionsHash(e); set {
					instrHash = h
				}
			}
			if d, ok := wire.ContextDeltaOf(e); ok {
				if added, updated, removed, hasSkills := wire.SkillChangesOf(d); hasSkills {
					notices = append(notices, SkillUpdateNotice{
						ID:      wire.ContextNoticeID(ref),
						AfterNo: lastAnchorNo,
						At:      le.At,
						Added:   added,
						Updated: updated,
						Removed: removed,
						Text:    wire.ContextFrozenText(e),
					})
				}
			}
		}
	}
	h := History{
		Rows:             rows,
		InstructionsHash: instrHash,
		EpochHasMemory:   epochHasMemory,
		ContextNotices:   notices,
	}
	if err := fill(h.Rows, bodies); err != nil {
		return History{}, err
	}
	if idx, ok := ResolveContextStart(path, h.Rows, seg); ok {
		h.ContextStart = h.Rows[idx].No
		h.ContextSummary = seg.Summary
	}
	return h, nil
}

// InstructionsHashScan folds the active instructions_hash and epoch memory
// presence by scanning committed entries backwards from newest to oldest. A
// ContextDelta only applies when an older ContextEpoch exists on the path;
// Done becomes true as soon as the latest ContextEpoch is reached. Superseded
// nodes are skipped.
type InstructionsHashScan struct {
	deltaHash      string
	haveDelta      bool
	hash           string
	epochHasMemory bool
	done           bool
}

// Step consumes the next older entry on the path and reports whether scanning
// can stop (the latest ContextEpoch has been resolved).
func (s *InstructionsHashScan) Step(e wire.Entry) bool {
	if n, ok := e.(wire.Node); s.done || ok && n.Superseded {
		return s.done
	}
	if ep, ok := wire.ContextEpochOf(e); ok {
		if s.haveDelta {
			s.hash = s.deltaHash
		} else {
			s.hash, _ = wire.EntryInstructionsHash(e)
		}
		s.epochHasMemory = wire.EpochHasMemory(ep)
		s.done = true
		return true
	}
	if !s.haveDelta {
		if h, set := wire.EntryInstructionsHash(e); set {
			s.deltaHash, s.haveDelta = h, true
		}
	}
	return false
}

// Hash returns the resolved instructions hash, or "" when no ContextEpoch was seen.
func (s *InstructionsHashScan) Hash() string { return s.hash }

// EpochHasMemory reports whether the resolved ContextEpoch carries non-empty memory.
func (s *InstructionsHashScan) EpochHasMemory() bool { return s.epochHasMemory }
