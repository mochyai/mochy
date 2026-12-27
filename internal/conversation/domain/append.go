package domain

import (
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Append checks entries against the view and returns the next view, the
// committed entries with their closed marks, and the facts to publish.
// points are the caller's resolved facts about segment ends outside this
// batch; endpoints inside the batch are resolved here. Lease validity
// is checked by the store in the same Tx; here only presence and key.
func (v WriteView) Append(expected kernel.Seq, lease *kernel.LeaseRef, entries []wire.Entry, points []PathPoint) (WriteView, []wire.Committed, []wire.Fact, error) {
	return v.AppendNumbered(expected, lease, entries, points, nil)
}

// StampNos writes store-allocated message numbers onto committed node entries
// and onto the MessageCommitted fact (if present) in node order.
func StampNos(committed []wire.Committed, facts []wire.Fact, nos []int64) {
	if len(nos) == 0 {
		return
	}
	ni := 0
	for i := range committed {
		if _, ok := committed[i].Entry.(wire.Node); ok && ni < len(nos) {
			committed[i].No = nos[ni]
			ni++
		}
	}
	for i := range facts {
		m, ok := facts[i].(wire.MessageCommitted)
		if !ok {
			continue
		}
		for j := range m.Nodes {
			if j < len(nos) {
				m.Nodes[j].No = nos[j]
			}
		}
		facts[i] = m
	}
}

// AppendNumbered is Append with nos, the message numbers the store
// allocated, given to the nodes in order.
func (v WriteView) AppendNumbered(expected kernel.Seq, lease *kernel.LeaseRef, entries []wire.Entry, points []PathPoint, nos []int64) (WriteView, []wire.Committed, []wire.Fact, error) {
	if v.Deleted {
		return v, nil, nil, ErrBranchDeleted
	}
	if expected != v.Head {
		return v, nil, nil, ErrSeqConflict
	}
	if lease == nil {
		return v, nil, nil, ErrLeaseRequired
	}
	if lease.Key != kernel.WriterKey(v.Branch) {
		return v, nil, nil, ErrLeaseMismatch
	}
	known := make(map[NodeRef]bool, len(points)+len(entries))
	for _, p := range points {
		known[p.Ref] = p.Closed
	}
	next := v.clone()
	committed := make([]wire.Committed, 0, len(entries))
	var facts []wire.Fact
	for _, e := range entries {
		ref := NodeRef{Branch: v.Branch, Seq: next.Head + 1}
		if err := next.check(e, known); err != nil {
			return v, nil, nil, err
		}
		c := next.apply(ref, e)
		known[ref] = c.Closed
		if _, ok := e.(wire.Node); ok && len(nos) > 0 {
			c.No, nos = nos[0], nos[1:]
		}
		if s, ok := e.(wire.Segment); ok {
			facts = append(facts, wire.SegmentCommitted{Tree: v.Tree, Branch: v.Branch, Seq: ref.Seq, UpTo: s.UpTo})
		}
		committed = append(committed, c)
	}
	if m, ok := messageFact(v.Tree, v.Branch, committed); ok {
		facts = append([]wire.Fact{m}, facts...)
	}
	return next, committed, facts, nil
}

func (v WriteView) check(e wire.Entry, known map[NodeRef]bool) error {
	switch e := e.(type) {
	case wire.Node:
		return v.checkNode(e)
	case wire.Segment:
		return v.checkSegment(e, known)
	case wire.Failure, wire.ContextEpochEntry, wire.ContextDeltaEntry:
		if len(v.OpenCalls) > 0 {
			return ErrToolCallOpen
		}
		return nil
	}
	return ErrEntryMisplaced
}

func (v WriteView) checkNode(n wire.Node) error {
	for _, p := range n.Parts {
		switch p := p.(type) {
		case wire.Image:
			if p.Data == "" && inline(p.Key) {
				return ErrInlineBlob
			}
		case wire.File:
			if inline(p.Key) {
				return ErrInlineBlob
			}
		}
	}
	return checkPairing(v.OpenCalls, n)
}

// checkPairing: a tool node is one result first, settling an open call,
// then what the tool returned besides its text; no other node carries a
// result, and while calls are open only tool nodes follow. A result of
// another run's call is how a new attempt closes dangling calls.
func checkPairing(open []wire.OpenCall, n wire.Node) error {
	for i, p := range n.Parts {
		if _, ok := p.(wire.ToolResult); ok && (i > 0 || n.Role != wire.RoleTool) {
			return ErrToolNodeShape
		}
	}
	if n.Superseded {
		return nil
	}
	if n.Role != wire.RoleTool {
		if len(open) > 0 {
			return ErrToolCallOpen
		}
		return nil
	}
	if len(n.Parts) == 0 {
		return ErrToolNodeShape
	}
	r, ok := n.Parts[0].(wire.ToolResult)
	if !ok {
		return ErrToolNodeShape
	}
	for _, c := range open {
		if c.CallID == r.CallID {
			return nil
		}
	}
	return ErrToolResultOrphan
}

func inline(key string) bool { return key == "" || strings.HasPrefix(key, "data:") }
