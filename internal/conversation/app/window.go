package app

import (
	"context"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
)

// BranchWindow is a bounded bottom-anchored page of one branch's visible
// history, with only the window's message bodies and any referenced ancestor
// nodes fetched from conv_log.
type BranchWindow struct {
	TreeID           kernel.TreeID
	Path             domain.Path
	Rows             []domain.Row
	More             bool
	Ancestors        []domain.AncestorNode
	ContextStart     int64
	ContextStartUID  string
	ContextSummary   string
	InstructionsHash string
	EpochHasMemory   bool
	ContextNotices   []domain.SkillUpdateNotice
	UsageBefore      *domain.UsageSummary
}

// ReadBranchWindow reads a bounded bottom-anchored window of branch b's visible
// path in one read snapshot without loading the full branch log into Go memory.
// It preserves ReadBranchRows + sliceRowWindow semantics identically, including
// error precedence (deleted 404 before foreign 403), delegate branches, context
// start, instructions hash, skill update notices, usage before tail, and
// cross-page attachment/origin resolution.
type ReadBranchWindow struct{ branches BranchRepo }

func NewReadBranchWindow(b BranchRepo) ReadBranchWindow { return ReadBranchWindow{branches: b} }

func (u ReadBranchWindow) Do(ctx context.Context, owner kernel.OwnerID, b kernel.BranchID, before int64, limit int) (BranchWindow, error) {
	v, err := u.branches.ReadView(ctx, b)
	if err != nil {
		return BranchWindow{}, err
	}
	if v.Deleted {
		return BranchWindow{}, domain.ErrBranchDeleted
	}
	if v.Owner != owner {
		return BranchWindow{}, domain.ErrForbidden
	}
	m, _, err := u.branches.Map(ctx, v.Tree)
	if err != nil {
		return BranchWindow{}, err
	}
	idx, err := u.branches.NodeIndex(ctx, v.Tree)
	if err != nil {
		return BranchWindow{}, err
	}
	path, allRows, err := domain.BranchPathSkeleton(m, idx, b)
	if err != nil {
		return BranchWindow{}, err
	}

	end := len(allRows)
	if before > 0 {
		end = sort.Search(len(allRows), func(i int) bool { return allRows[i].No >= before })
	}
	start, more := 0, false
	if limit > 0 && end > limit {
		start = end - limit
		more = true
	}
	window := allRows[start:end]

	out := BranchWindow{
		TreeID: v.Tree,
		Path:   path,
		Rows:   window,
		More:   more,
	}

	// 1. Fetch ONLY the visible node bodies covering window[0..len-1].
	if len(window) > 0 {
		bodies := make(map[wire.NodeRef]domain.LogEntry, len(window))
		type seqRange struct {
			branch   kernel.BranchID
			min, max kernel.Seq
		}
		var ranges []seqRange
		rangeIdx := make(map[kernel.BranchID]int)
		for _, r := range window {
			if i, ok := rangeIdx[r.Ref.Branch]; ok {
				ranges[i].min = min(ranges[i].min, r.Ref.Seq)
				ranges[i].max = max(ranges[i].max, r.Ref.Seq)
			} else {
				rangeIdx[r.Ref.Branch] = len(ranges)
				ranges = append(ranges, seqRange{branch: r.Ref.Branch, min: r.Ref.Seq, max: r.Ref.Seq})
			}
		}
		for _, rg := range ranges {
			es, err := u.branches.ReadWindowNodes(ctx, rg.branch, rg.min, rg.max)
			if err != nil {
				return BranchWindow{}, err
			}
			for _, le := range es {
				bodies[wire.NodeRef{Branch: rg.branch, Seq: le.Seq}] = le
			}
		}
		if err := domain.FillWindow(window, bodies); err != nil {
			return BranchWindow{}, err
		}
	}

	// 2. ContextStart (No, UID, Summary) from WriteView.Segment.
	var seg *wire.Segment
	if v.Segment != nil {
		s := v.Segment.Segment
		seg = &s
	}
	if csIdx, ok := domain.ResolveContextStart(path, allRows, seg); ok {
		csRow := allRows[csIdx]
		out.ContextStart = csRow.No
		out.ContextSummary = seg.Summary
		if csIdx >= start && csIdx < end {
			out.ContextStartUID = wire.NodeUID(window[csIdx-start].Node)
		} else {
			es, err := u.branches.ReadLog(ctx, csRow.Ref.Branch, csRow.Ref.Seq, csRow.Ref.Seq)
			if err != nil {
				return BranchWindow{}, err
			}
			if len(es) != 1 {
				return BranchWindow{}, fmt.Errorf("%w: %s seq %d missing from log", wire.ErrMalformedEntry, csRow.Ref.Branch, csRow.Ref.Seq)
			}
			e, err := wire.Upcast(es[0].Raw)
			if err != nil {
				return BranchWindow{}, err
			}
			n, isNode := e.(wire.Node)
			if !isNode {
				return BranchWindow{}, fmt.Errorf("%w: %s seq %d is not a node", wire.ErrMalformedEntry, csRow.Ref.Branch, csRow.Ref.Seq)
			}
			out.ContextStartUID = wire.NodeUID(n)
		}
	}

	// 3. InstructionsHash & EpochHasMemory via bounded backward SQL context scan.
	out.InstructionsHash, out.EpochHasMemory, err = u.resolveContextState(ctx, path)
	if err != nil {
		return BranchWindow{}, err
	}

	// 4. ContextNotices strictly belonging to window [start, end).
	out.ContextNotices, err = u.resolveWindowNotices(ctx, path, allRows, start, end)
	if err != nil {
		return BranchWindow{}, err
	}

	// 5. Pure-SQL UsageBefore (ONLY on initial tail load when before == 0 && start > 0).
	if before == 0 && start > 0 {
		prefixes := prefixesBeforeRef(path, allRows[start].Ref)
		if len(prefixes) > 0 {
			sum, err := u.branches.SumUsageBefore(ctx, prefixes)
			if err != nil {
				return BranchWindow{}, err
			}
			if sum.Rounds > 0 {
				sum.BeforeNo = allRows[start].No
				out.UsageBefore = &sum
			}
		}
	}

	// 6. Cross-page ancestor nodes referenced by window rows (attachment:/... or SourceRef).
	if len(window) > 0 && start > 0 {
		out.Ancestors, err = u.resolveWindowAncestors(ctx, path, window)
		if err != nil {
			return BranchWindow{}, err
		}
	}

	return out, nil
}

const contextScanBatch = 64

func (u ReadBranchWindow) resolveContextState(ctx context.Context, path domain.Path) (string, bool, error) {
	var scan domain.InstructionsHashScan
	for i := len(path) - 1; i >= 0; i-- {
		pr := path[i]
		for hi := pr.UpTo; hi >= 2; {
			es, err := u.branches.ReadContextEntriesDesc(ctx, pr.Branch, 2, hi, contextScanBatch)
			if err != nil {
				return "", false, err
			}
			for _, le := range es {
				e, err := wire.Upcast(le.Raw)
				if err != nil {
					return "", false, err
				}
				if scan.Step(e) {
					return scan.Hash(), scan.EpochHasMemory(), nil
				}
			}
			if len(es) < contextScanBatch {
				break
			}
			nextHi := es[len(es)-1].Seq - 1
			if nextHi >= hi {
				break
			}
			hi = nextHi
		}
	}
	return scan.Hash(), scan.EpochHasMemory(), nil
}

type noticeAnchor struct {
	ord domain.PathOrd
	no  int64
}

func (u ReadBranchWindow) resolveWindowNotices(ctx context.Context, path domain.Path, allRows []domain.Row, start, end int) ([]domain.SkillUpdateNotice, error) {
	if start == end && len(allRows) > 0 {
		return nil, nil
	}
	if len(path) == 0 {
		return nil, nil
	}
	anchors := make([]noticeAnchor, 0, len(allRows))
	for _, r := range allRows {
		if wire.IsNoticeAnchor(r.Node.Role) {
			ord, _ := path.Ord(r.Ref)
			anchors = append(anchors, noticeAnchor{ord: ord, no: r.No})
		}
	}

	lo := domain.PathOrd{Prefix: 0, Seq: 2}
	if start > 0 {
		sOrd, _ := path.Ord(allRows[start].Ref)
		lo = nextPathOrd(path, sOrd)
	}
	hi := domain.PathOrd{Prefix: len(path) - 1, Seq: path[len(path)-1].UpTo}
	if end < len(allRows) {
		for k := end; k < len(allRows); k++ {
			if wire.IsNoticeAnchor(allRows[k].Node.Role) {
				aOrd, _ := path.Ord(allRows[k].Ref)
				var ok bool
				hi, ok = prevPathOrd(path, aOrd)
				if !ok {
					return nil, nil
				}
				break
			}
		}
	}
	if lo.Prefix >= len(path) || hi.Prefix < 0 || lo.Compare(hi) > 0 {
		return nil, nil
	}

	var out []domain.SkillUpdateNotice
	for i := lo.Prefix; i <= hi.Prefix; i++ {
		pr := path[i]
		fromSeq := kernel.Seq(2)
		if i == lo.Prefix {
			fromSeq = max(fromSeq, lo.Seq)
		}
		toSeq := pr.UpTo
		if i == hi.Prefix {
			toSeq = min(toSeq, hi.Seq)
		}
		if fromSeq > toSeq {
			continue
		}
		es, err := u.branches.ReadContextDeltas(ctx, pr.Branch, fromSeq, toSeq)
		if err != nil {
			return nil, err
		}
		for _, le := range es {
			e, err := wire.Upcast(le.Raw)
			if err != nil {
				return nil, err
			}
			if n, isNode := e.(wire.Node); isNode && n.Superseded {
				continue
			}
			d, ok := wire.ContextDeltaOf(e)
			if !ok {
				continue
			}
			added, updated, removed, hasSkills := wire.SkillChangesOf(d)
			if !hasSkills {
				continue
			}
			ref := wire.NodeRef{Branch: pr.Branch, Seq: le.Seq}
			refOrd := domain.PathOrd{Prefix: i, Seq: le.Seq}
			afterNo := anchorBefore(anchors, refOrd)
			if start > 0 && afterNo < allRows[start].No {
				continue
			}
			if end < len(allRows) && afterNo >= allRows[end].No {
				continue
			}
			out = append(out, domain.SkillUpdateNotice{
				ID:      wire.ContextNoticeID(ref),
				AfterNo: afterNo,
				At:      le.At,
				Added:   added,
				Updated: updated,
				Removed: removed,
				Text:    wire.ContextFrozenText(e),
			})
		}
	}
	return out, nil
}

func anchorBefore(anchors []noticeAnchor, refOrd domain.PathOrd) int64 {
	i := sort.Search(len(anchors), func(i int) bool { return anchors[i].ord.Compare(refOrd) >= 0 })
	if i == 0 {
		return 0
	}
	return anchors[i-1].no
}

func nextPathOrd(path domain.Path, o domain.PathOrd) domain.PathOrd {
	if o.Seq < path[o.Prefix].UpTo {
		return domain.PathOrd{Prefix: o.Prefix, Seq: o.Seq + 1}
	}
	return domain.PathOrd{Prefix: o.Prefix + 1, Seq: 2}
}

func prevPathOrd(path domain.Path, o domain.PathOrd) (domain.PathOrd, bool) {
	if o.Seq > 2 {
		return domain.PathOrd{Prefix: o.Prefix, Seq: o.Seq - 1}, true
	}
	for p := o.Prefix - 1; p >= 0; p-- {
		if path[p].UpTo >= 2 {
			return domain.PathOrd{Prefix: p, Seq: path[p].UpTo}, true
		}
	}
	return domain.PathOrd{}, false
}

// prefixesBeforeRef returns the exact prefix segments of path strictly before ref.
func prefixesBeforeRef(path domain.Path, ref wire.NodeRef) []domain.PrefixRef {
	ord, ok := path.Ord(ref)
	if !ok {
		return nil
	}
	out := make([]domain.PrefixRef, 0, ord.Prefix+1)
	for i := 0; i < ord.Prefix; i++ {
		if path[i].UpTo >= 2 {
			out = append(out, path[i])
		}
	}
	if ord.Seq > 2 {
		out = append(out, domain.PrefixRef{Branch: path[ord.Prefix].Branch, UpTo: ord.Seq - 1})
	}
	return out
}

// resolveWindowAncestors fetches only the visible ancestor nodes strictly
// preceding window[0] that are referenced by window rows (via Image.SourceRef
// or assistant text attachment:/node/idx), enforcing strict targetOrd < sourceOrd
// on every hop so forward references and cycles are never accepted.
func (u ReadBranchWindow) resolveWindowAncestors(ctx context.Context, path domain.Path, window []domain.Row) ([]domain.AncestorNode, error) {
	prefixes := prefixesBeforeRef(path, window[0].Ref)
	if len(prefixes) == 0 {
		return nil, nil
	}
	inWindow := make(map[kernel.NodeID]struct{}, len(window))
	for _, r := range window {
		inWindow[r.Node.ID] = struct{}{}
	}
	loaded := make(map[kernel.NodeID]domain.AncestorNode)
	accepted := make(map[kernel.NodeID]domain.AncestorNode)
	maxSourceOrd := make(map[kernel.NodeID]domain.PathOrd, len(window))
	queried := make(map[kernel.NodeID]struct{}, len(window))
	var frontier []kernel.NodeID

	var accept func(a domain.AncestorNode, aOrd domain.PathOrd)
	var enqueue func(id kernel.NodeID, sourceOrd domain.PathOrd)

	accept = func(a domain.AncestorNode, aOrd domain.PathOrd) {
		if _, done := accepted[a.Node.ID]; done {
			return
		}
		accepted[a.Node.ID] = a
		for _, p := range a.Node.Parts {
			if img, ok := p.(wire.Image); ok && !img.SourceRef.IsZero() {
				enqueue(img.SourceRef.Node, aOrd)
			}
		}
	}

	enqueue = func(id kernel.NodeID, sourceOrd domain.PathOrd) {
		if id == "" {
			return
		}
		if _, ok := inWindow[id]; ok {
			return
		}
		if prev, seen := maxSourceOrd[id]; seen && sourceOrd.Compare(prev) <= 0 {
			return
		}
		maxSourceOrd[id] = sourceOrd
		if a, ok := loaded[id]; ok {
			if aOrd, ok := path.Ord(a.Ref); ok && aOrd.Compare(sourceOrd) < 0 {
				accept(a, aOrd)
			}
			return
		}
		if _, q := queried[id]; !q {
			queried[id] = struct{}{}
			frontier = append(frontier, id)
		}
	}

	for _, r := range window {
		rOrd, ok := path.Ord(r.Ref)
		if !ok {
			continue
		}
		collectNodeRefIDs(r.Node, func(id kernel.NodeID) {
			enqueue(id, rOrd)
		})
	}
	for len(frontier) > 0 {
		batch := frontier
		frontier = nil
		fetched, err := u.branches.ReadNodesByID(ctx, prefixes, batch)
		if err != nil {
			return nil, err
		}
		for _, a := range fetched {
			loaded[a.Node.ID] = a
			aOrd, ok := path.Ord(a.Ref)
			if !ok {
				continue
			}
			if limitOrd, has := maxSourceOrd[a.Node.ID]; has && aOrd.Compare(limitOrd) < 0 {
				accept(a, aOrd)
			}
		}
	}
	if len(accepted) == 0 {
		return nil, nil
	}
	out := make([]domain.AncestorNode, 0, len(accepted))
	for _, a := range accepted {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b domain.AncestorNode) int {
		oa, _ := path.Ord(a.Ref)
		ob, _ := path.Ord(b.Ref)
		return oa.Compare(ob)
	})
	return out, nil
}

func collectNodeRefIDs(n wire.Node, add func(kernel.NodeID)) {
	var texts []string
	for _, p := range n.Parts {
		switch pt := p.(type) {
		case wire.Image:
			if !pt.SourceRef.IsZero() {
				add(pt.SourceRef.Node)
			}
		case wire.Text:
			if n.Role == wire.RoleAssistant {
				texts = append(texts, pt.Text)
			}
		}
	}
	if len(texts) > 0 {
		for _, ref := range resourceuri.FindAttachments(strings.Join(texts, "\n")) {
			add(ref.Node)
		}
	}
}
