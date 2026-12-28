package app

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

type branches struct{ *repos }

func (r branches) LockBranch(context.Context, kernel.BranchID) error { return nil }

func (r branches) WriteView(_ context.Context, b kernel.BranchID) (domain.WriteView, error) {
	r.f.views++
	x, ok := r.st.branches[b]
	if !ok {
		return domain.WriteView{}, domain.ErrBranchDeleted
	}
	v := x.view
	v.Deleted = x.deleted
	return v, nil
}

func (r branches) ReadView(ctx context.Context, b kernel.BranchID) (domain.WriteView, error) {
	return r.WriteView(ctx, b)
}

func (r branches) ForkPoint(_ context.Context, n kernel.NodeID) (wire.NodeRef, bool, error) {
	x, ok := r.st.nodes[n]
	if !ok {
		return wire.NodeRef{}, false, domain.ErrForkPointInvalid
	}
	return x.ref, x.closed, nil
}

func (r branches) Map(_ context.Context, t kernel.TreeID) (domain.TreeMap, map[kernel.BranchID]int64, error) {
	var rows []domain.MapRow
	epochs := map[kernel.BranchID]int64{}
	for b, x := range r.st.branches {
		if x.row.Tree != t {
			continue
		}
		row := domain.MapRow{BranchRow: x.row, Head: x.view.Head, Leaf: x.view.Leaf, Deleted: x.deleted}
		if n, ok := r.st.nodes[x.view.Leaf]; ok && n.ref.Branch == b {
			row.LeafSeq, row.LeafAt = n.ref.Seq, fakeAt(n.ref.Seq)
		}
		rows = append(rows, row)
		epochs[b] = x.epoch
	}
	return domain.NewTreeMap(t, rows), epochs, nil
}

func (r branches) Genesis(_ context.Context, row domain.BranchRow, e wire.Entry, v domain.WriteView) (bool, error) {
	if _, ok := r.st.branches[row.Branch]; ok {
		return true, nil
	}
	raw, err := wire.Encode(e)
	if err != nil {
		return false, err
	}
	r.st.branches[row.Branch] = fbranch{row: row, view: v, log: []wire.RawEntry{raw}, lastAt: row.CreatedAt}
	return false, nil
}

func (r branches) BumpChildEpoch(_ context.Context, parent kernel.BranchID) error {
	x, ok := r.st.branches[parent]
	if !ok || x.deleted {
		return domain.ErrBranchDeleted
	}
	x.epoch++
	r.st.branches[parent] = x
	return nil
}

func (r branches) Append(_ context.Context, b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef, next domain.WriteView, cs []wire.Committed) ([]int64, error) {
	r.f.appends++
	if err := r.f.failAppends[r.f.appends]; err != nil {
		return nil, err
	}
	x, ok := r.st.branches[b]
	if !ok || x.deleted {
		return nil, domain.ErrBranchDeleted
	}
	if x.view.Head != expected {
		return nil, domain.ErrSeqConflict
	}
	l := r.st.leases[lease.Key]
	if !l.held || l.gen != lease.Gen {
		return nil, errLeaseLost
	}
	var assigned []int64
	for _, c := range cs {
		raw, err := wire.Encode(c.Entry)
		if err != nil {
			return nil, err
		}
		x.log = append(x.log[:len(x.log):len(x.log)], raw)
		if n, ok := c.Entry.(wire.Node); ok {
			no := c.No
			if no == 0 {
				r.st.lastNo++
				no = r.st.lastNo
				assigned = append(assigned, no)
			}
			r.st.nodes[n.ID] = fnode{ref: c.Ref, closed: c.Closed, no: no, role: n.Role}
		}
	}
	x.view = next
	r.st.lastEvent++
	x.lastAt = x.row.CreatedAt.Add(time.Duration(r.st.lastEvent) * time.Second)
	r.st.branches[b] = x
	return assigned, nil
}

func (r branches) ReadRange(_ context.Context, b kernel.BranchID, from, to kernel.Seq) ([]wire.RawEntry, error) {
	x, ok := r.st.branches[b]
	if !ok {
		return nil, domain.ErrBranchDeleted
	}
	from, to = max(from, 1), min(to, kernel.Seq(len(x.log)))
	if from > to {
		return nil, nil
	}
	return append([]wire.RawEntry(nil), x.log[from-1:to]...), nil
}

func (r branches) MarkDeleted(_ context.Context, b kernel.BranchID, ifEpoch int64, _ time.Time) error {
	if r.f.forkRaces > 0 {
		r.f.forkRaces--
		return ErrForkRace
	}
	x, ok := r.st.branches[b]
	if !ok {
		return domain.ErrBranchDeleted
	}
	if x.epoch != ifEpoch {
		return ErrForkRace
	}
	x.deleted = true
	r.st.branches[b] = x
	return nil
}

// fakeAt is the write time the fake gives every entry at seq.
func fakeAt(seq kernel.Seq) time.Time { return time.Unix(1000+int64(seq), 0).UTC() }

func (r branches) NextNos(_ context.Context, n int) ([]int64, error) {
	out := make([]int64, n)
	for i := range out {
		r.st.lastNo++
		out[i] = r.st.lastNo
	}
	return out, nil
}

func (r branches) Point(_ context.Context, n kernel.NodeID) (NodePoint, error) {
	x, ok := r.st.nodes[n]
	if !ok {
		return NodePoint{}, domain.ErrForkPointInvalid
	}
	return NodePoint{ID: n, Ref: x.ref, No: x.no, Closed: x.closed}, nil
}

func (r branches) PointByNo(ctx context.Context, no int64) (NodePoint, error) {
	for id, x := range r.st.nodes {
		if x.no == no {
			return r.Point(ctx, id)
		}
	}
	return NodePoint{}, domain.ErrForkPointInvalid
}

func (r branches) ReadLog(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	raw, err := r.ReadRange(ctx, b, from, to)
	if err != nil {
		return nil, err
	}
	nos := map[kernel.Seq]int64{}
	for _, x := range r.st.nodes {
		if x.ref.Branch == b {
			nos[x.ref.Seq] = x.no
		}
	}
	out := make([]domain.LogEntry, len(raw))
	for i, e := range raw {
		seq := max(from, 1) + kernel.Seq(i)
		out[i] = domain.LogEntry{Seq: seq, No: nos[seq], At: fakeAt(seq), Raw: e}
	}
	return out, nil
}

func (r branches) ReadWindowNodes(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	all, err := r.ReadLog(ctx, b, max(from, 2), to)
	if err != nil {
		return nil, err
	}
	var out []domain.LogEntry
	for _, le := range all {
		e, err := wire.Upcast(le.Raw)
		if err != nil {
			return nil, err
		}
		if n, ok := e.(wire.Node); ok && n.Role != wire.RoleInjection {
			out = append(out, le)
		}
	}
	return out, nil
}

func (r branches) ReadContextEntriesDesc(ctx context.Context, b kernel.BranchID, from, to kernel.Seq, limit int) ([]domain.LogEntry, error) {
	all, err := r.ReadLog(ctx, b, max(from, 2), to)
	if err != nil {
		return nil, err
	}
	var out []domain.LogEntry
	for i := len(all) - 1; i >= 0; i-- {
		le := all[i]
		e, err := wire.Upcast(le.Raw)
		if err != nil {
			return nil, err
		}
		if le.Raw.Type.Kind == wire.KindContextEpoch || le.Raw.Type.Kind == wire.KindContextDelta {
			out = append(out, le)
		} else if n, ok := e.(wire.Node); ok && n.Role == wire.RoleInjection {
			out = append(out, le)
		}
		if limit > 0 && len(out) >= limit {
			break
		}
	}
	return out, nil
}

func (r branches) ReadContextDeltas(ctx context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	all, err := r.ReadLog(ctx, b, max(from, 2), to)
	if err != nil {
		return nil, err
	}
	var out []domain.LogEntry
	for _, le := range all {
		e, err := wire.Upcast(le.Raw)
		if err != nil {
			return nil, err
		}
		if le.Raw.Type.Kind == wire.KindContextDelta {
			out = append(out, le)
		} else if n, ok := e.(wire.Node); ok && n.Role == wire.RoleInjection {
			out = append(out, le)
		}
	}
	return out, nil
}

func (r branches) SumUsageBefore(ctx context.Context, prefixes []domain.PrefixRef) (domain.UsageSummary, error) {
	var total domain.UsageSummary
	for _, pr := range prefixes {
		es, err := r.ReadLog(ctx, pr.Branch, 2, pr.UpTo)
		if err != nil {
			return domain.UsageSummary{}, err
		}
		for _, le := range es {
			e, err := wire.Upcast(le.Raw)
			if err != nil {
				return domain.UsageSummary{}, err
			}
			n, ok := e.(wire.Node)
			if !ok || n.Role != wire.RoleAssistant || n.Usage == nil {
				continue
			}
			u := n.Usage
			if u.Input <= 0 && u.Output <= 0 && u.GeneratedImages <= 0 {
				continue
			}
			total.Input += max(0, u.Input)
			total.Output += max(0, u.Output)
			total.CacheRead += max(0, u.CacheRead)
			total.GeneratedImages += max(0, u.GeneratedImages)
			total.Rounds++
		}
	}
	return total, nil
}

func (r branches) ReadNodesByID(ctx context.Context, prefixes []domain.PrefixRef, ids []kernel.NodeID) ([]domain.AncestorNode, error) {
	want := make(map[kernel.NodeID]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	var out []domain.AncestorNode
	for _, pr := range prefixes {
		es, err := r.ReadLog(ctx, pr.Branch, 2, pr.UpTo)
		if err != nil {
			return nil, err
		}
		for _, le := range es {
			e, err := wire.Upcast(le.Raw)
			if err != nil {
				return nil, err
			}
			if n, ok := e.(wire.Node); ok && n.Role != wire.RoleInjection && want[n.ID] {
				out = append(out, domain.AncestorNode{Ref: wire.NodeRef{Branch: pr.Branch, Seq: le.Seq}, Node: n})
			}
		}
	}
	return out, nil
}

func (r branches) NodeIndex(_ context.Context, t kernel.TreeID) ([]domain.IndexNode, error) {
	var out []domain.IndexNode
	for _, x := range r.st.nodes {
		if r.st.branches[x.ref.Branch].row.Tree == t {
			out = append(out, domain.IndexNode{Ref: x.ref, No: x.no, Role: x.role})
		}
	}
	return out, nil
}

func (r branches) LastNodeAt(_ context.Context, b kernel.BranchID, upTo kernel.Seq) (kernel.Seq, int64, bool, error) {
	r.f.lastNodeAt++
	var (
		seq kernel.Seq
		no  int64
	)
	for _, x := range r.st.nodes {
		if x.ref.Branch == b && x.ref.Seq <= upTo && x.ref.Seq > seq {
			seq, no = x.ref.Seq, x.no
		}
	}
	return seq, no, seq > 0, nil
}

func (r branches) ReadPhysicalRange(_ context.Context, _ kernel.OwnerID, b kernel.BranchID, _, _ kernel.Seq) (domain.PhysicalSlice, error) {
	return domain.PhysicalSlice{BranchID: b}, nil
}
