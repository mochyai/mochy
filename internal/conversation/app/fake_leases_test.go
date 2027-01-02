package app

import (
	"context"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

type metas struct{ *repos }

// Get of a missing meta is ErrBranchDeleted: only a purge removes one, and
// the use cases tell a gone branch by it.
func (r metas) Get(_ context.Context, b kernel.BranchID) (domain.BranchMeta, error) {
	s, ok := r.st.metas[b]
	if !ok {
		return domain.BranchMeta{}, domain.ErrBranchDeleted
	}
	return domain.RestoreMeta(s), nil
}

func (r metas) Titles(_ context.Context, ids []kernel.BranchID) (map[kernel.BranchID]string, error) {
	out := make(map[kernel.BranchID]string, len(ids))
	for _, b := range ids {
		if s, ok := r.st.metas[b]; ok && s.Title != nil {
			out[b] = s.Title.Text
		}
	}
	return out, nil
}

func (r metas) Insert(_ context.Context, m domain.BranchMeta) error {
	if _, ok := r.st.metas[m.Branch()]; !ok {
		r.st.metas[m.Branch()] = m.Snapshot()
	}
	return nil
}

func (r metas) Save(_ context.Context, m domain.BranchMeta) error {
	if r.f.metaConflicts > 0 {
		r.f.metaConflicts--
		return domain.ErrMetaVersionConflict
	}
	cur, ok := r.st.metas[m.Branch()]
	if !ok || cur.Version != m.Version() {
		return domain.ErrMetaVersionConflict
	}
	s := m.Snapshot()
	s.Version++
	r.st.metas[m.Branch()] = s
	return nil
}

// leases time nothing: a lease is held until released.
type leases struct{ *repos }

func (r leases) Acquire(_ context.Context, key string) (kernel.LeaseRef, error) {
	l := r.st.leases[key]
	if l.held {
		return kernel.LeaseRef{}, ErrLeaseHeld
	}
	l = flease{gen: l.gen + 1, holder: "process", held: true}
	r.st.leases[key] = l
	return kernel.LeaseRef{Key: key, Gen: l.gen}, nil
}

// holds counts the Holds still open, as store.Process's register does.
type holds struct{ open map[string]int }

func newHolds() *holds { return &holds{open: map[string]int{}} }

func (h *holds) Hold(ctx context.Context, key string) (context.Context, func()) {
	h.open[key]++
	return ctx, func() { h.open[key]-- }
}

func (r leases) Release(_ context.Context, ref kernel.LeaseRef) error {
	l := r.st.leases[ref.Key]
	if !l.held || l.gen != ref.Gen {
		return errLeaseLost
	}
	l.held = false
	r.st.leases[ref.Key] = l
	return nil
}

func (r leases) Forget(_ context.Context, key string) error {
	if r.st.leases[key].held {
		return ErrLeaseHeld
	}
	delete(r.st.leases, key)
	return nil
}

type facts struct{ *repos }

func (r facts) Publish(_ context.Context, fs ...wire.Fact) error {
	r.st.facts = append(r.st.facts, fs...)
	return nil
}

func (r metas) AutoTitle(_ context.Context, b kernel.BranchID, t domain.Title) (bool, error) {
	m, ok := r.st.metas[b]
	if !ok || m.Deleted || m.Title != nil {
		return false, nil
	}
	m.Title = &t
	m.Version++
	r.st.metas[b] = m
	return true, nil
}
