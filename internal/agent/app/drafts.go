package app

import (
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// GetDraft returns a tree's draft, nil when there is none.
type GetDraft struct{ tx txRepos }

func NewGetDraft(t store.Transactor, b Binder, rb ...ReadBinder) *GetDraft {
	var readBind ReadBinder
	if len(rb) > 0 {
		readBind = rb[0]
	}
	return &GetDraft{tx: txRepos{t: t, b: b, rb: readBind}}
}

func (u *GetDraft) Do(ctx context.Context, p kernel.Principal, tree kernel.TreeID) (*domain.Draft, error) {
	var d *domain.Draft
	err := u.tx.read(ctx, func(r Repos) error {
		var err error
		d, err = r.Drafts.Get(p.Owner, tree)
		return err
	})
	return d, err
}

// EditDraftInput replaces a draft's Spec. ExpectedVersion 0 creates the
// draft from Base, which is read only then. A Spec leaving the memory
// sections unset keeps the draft's, or on creation Base's
// (domain.KeepMemorySections).
type EditDraftInput struct {
	Tree            kernel.TreeID
	Base            domain.PresetID
	Spec            domain.Spec
	ExpectedVersion int64
}

// Trees is conversation's tree owner read: a missing or deleted tree is
// conversation/domain.ErrTreeNotFound.
type Trees interface {
	TreeOwner(ctx context.Context, tree kernel.TreeID) (kernel.OwnerID, error)
}

// EditDraft creates or edits a tree's draft.
type EditDraft struct {
	presets Presets
	trees   Trees
	tx      txRepos
	checker specChecker
	o       options
}

func NewEditDraft(p Presets, trees Trees, t store.Transactor, b Binder, g ToolGroups, gs GlobalSkills, us UserSkills, opts ...Option) *EditDraft {
	return &EditDraft{presets: p, trees: trees, tx: txRepos{t: t, b: b}, checker: newChecker(g, gs, us), o: newOptions(opts)}
}

// Do refuses a tree that is not the caller's before anything is read or
// written for it.
func (u *EditDraft) Do(ctx context.Context, p kernel.Principal, in EditDraftInput) (domain.Draft, error) {
	if err := u.ownTree(ctx, p.Owner, in.Tree); err != nil {
		return domain.Draft{}, err
	}
	if err := u.checker.check(ctx, p.Owner, in.Spec); err != nil {
		return domain.Draft{}, err
	}
	var base domain.PresetRef
	if in.ExpectedVersion == 0 {
		v, err := agentView(ctx, u.presets, u.o.builtins(), p.Owner, in.Base)
		if err != nil {
			return domain.Draft{}, err
		}
		base = v.Ref
		in.Spec = domain.KeepMemorySections(in.Spec, v.Spec)
	}
	var out domain.Draft
	err := u.tx.do(ctx, func(r Repos) error {
		next, err := u.next(r, p.Owner, in, base)
		if err != nil {
			return err
		}
		out = next
		return r.Drafts.Save(next, in.ExpectedVersion)
	})
	return out, err
}

// ownTree answers another owner's tree as a missing one: a draft is keyed
// by the caller and the tree, so a draft there would be an orphan row, and
// the refusal tells nothing about the tree.
func (u *EditDraft) ownTree(ctx context.Context, owner kernel.OwnerID, tree kernel.TreeID) error {
	o, err := u.trees.TreeOwner(ctx, tree)
	if err == nil && o != owner {
		err = fmt.Errorf("%w: tree %s", convdomain.ErrTreeNotFound, tree)
	}
	return err
}

func (u *EditDraft) next(r Repos, owner kernel.OwnerID, in EditDraftInput, base domain.PresetRef) (domain.Draft, error) {
	if in.ExpectedVersion == 0 {
		d, _, err := domain.StartDraft(owner, in.Tree, base, in.Spec)
		return d, err
	}
	cur, err := r.Drafts.Get(owner, in.Tree)
	if err != nil {
		return domain.Draft{}, err
	}
	if cur == nil {
		return domain.Draft{}, domain.ErrDraftNotFound
	}
	if cur.Version() != in.ExpectedVersion {
		return domain.Draft{}, domain.ErrConflict
	}
	d, _, err := cur.Edit(domain.KeepMemorySections(in.Spec, cur.Spec()))
	return d, err
}

// DiscardDraft deletes a tree's draft under a version CAS.
type DiscardDraft struct{ tx txRepos }

func NewDiscardDraft(t store.Transactor, b Binder) *DiscardDraft {
	return &DiscardDraft{tx: txRepos{t: t, b: b}}
}

func (u *DiscardDraft) Do(ctx context.Context, p kernel.Principal, tree kernel.TreeID, expectedVersion int64) error {
	return u.tx.do(ctx, func(r Repos) error {
		return r.Drafts.Delete(p.Owner, tree, expectedVersion)
	})
}

// PurgeTreeDrafts deletes the drafts of a deleted tree inside the caller's
// tail transaction; it opens none. Redelivery is harmless.
func PurgeTreeDrafts(r Repos, tree kernel.TreeID) error {
	return r.Drafts.DeleteTree(tree)
}
