// Package app holds the agent use cases and the ports they call.
package app

import (
	"context"
	"slices"

	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

// Presets stores user presets keyed by (owner, id) with (owner, name)
// unique. Create returns the existing row for the same id and Spec,
// ErrConflict for the same id with another Spec, ErrNameTaken on a name
// clash. A failed version CAS is ErrConflict; a missing row ErrPresetNotFound.
// Save (domain.Preset.Replace) and Patch (domain.Preset.ApplyOverrides)
// apply the edit to the row their version CAS replaces, inside one write
// transaction, never to a copy read before it.
// ListAt reads owner's presets in list order on the caller's snapshot without
// opening a new transaction.
type Presets interface {
	Get(ctx context.Context, owner kernel.OwnerID, id domain.PresetID) (domain.Preset, error)
	List(ctx context.Context, owner kernel.OwnerID) ([]domain.Preset, error)
	ListAt(sn store.Snapshot, owner kernel.OwnerID) ([]domain.Preset, error)
	Create(ctx context.Context, p domain.Preset) (domain.Preset, error)
	Save(ctx context.Context, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64, spec domain.Spec) (domain.Preset, error)
	Patch(ctx context.Context, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64, name *string, ov domain.PresetOverrides) (domain.Preset, error)
	Delete(ctx context.Context, owner kernel.OwnerID, id domain.PresetID, expectedVersion int64) error
}

// PresetOrder sets the list order of an owner's presets in one transaction:
// order must name each of them once (domain.CheckOrder), checked against
// the rows inside that transaction, or nothing changes. Positions are not
// versioned content, so no preset's version moves.
type PresetOrder interface {
	Reorder(ctx context.Context, owner kernel.OwnerID, order []domain.PresetID) error
}

// Repos is bound to one store.Tx and lives no longer than it; only
// agent/data/sql.Bind constructs it.
type Repos struct {
	Drafts           Drafts
	BranchSelections BranchSelections
}

// Transactor opens a use case's own short transaction; store.DB is one. It
// fails with store.ErrNestedTx on a ctx that already carries one (D-r3-3).
type Transactor interface {
	InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error
}

// Binder returns the Repos bound to tx; agent/data/sql's Store.Bind is one.
type Binder func(tx store.Tx) Repos

// ReadBinder returns read-only Repos bound to a snapshot; agent/data/sql's
// Store.BindRead is one.
type ReadBinder func(sn store.Snapshot) Repos

// txRepos runs fn in one Tx of t with the Repos b binds to it, or on a
// read-only snapshot via rb when read is used.
type txRepos struct {
	t  Transactor
	b  Binder
	rb ReadBinder
}

func (a txRepos) do(ctx context.Context, fn func(r Repos) error) error {
	return a.t.InTx(ctx, func(_ context.Context, tx store.Tx) error { return fn(a.b(tx)) })
}

func (a txRepos) read(ctx context.Context, fn func(r Repos) error) error {
	if a.rb != nil {
		if rdb, ok := a.t.(interface {
			Read(ctx context.Context, fn func(ctx context.Context, s store.Snapshot) error) error
		}); ok {
			return rdb.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
				return fn(a.rb(sn))
			})
		}
	}
	return a.do(ctx, fn)
}

// Drafts works on the bound transaction. Get returns nil when there is no
// draft. Save with expectedVersion 0 creates only if absent; a concurrent
// first edit gets ErrConflict. DeleteTree is idempotent.
type Drafts interface {
	Get(owner kernel.OwnerID, tree kernel.TreeID) (*domain.Draft, error)
	Save(d domain.Draft, expectedVersion int64) error
	Delete(owner kernel.OwnerID, tree kernel.TreeID, expectedVersion int64) error
	DeleteTree(tree kernel.TreeID) error
}

// BranchSelections stores per-branch agent selections on a bound transaction.
// Get returns nil when no selection has been stored for (owner, branch).
// Save uses optimistic CAS on expectedVersion (0 creates only if absent);
// a version mismatch returns domain.ErrConflict. DeleteBranches is idempotent.
type BranchSelections interface {
	Get(owner kernel.OwnerID, branch kernel.BranchID) (*BranchSelection, error)
	Save(s BranchSelection, expectedVersion int64) error
	DeleteBranches(owner kernel.OwnerID, branches []kernel.BranchID) error
}

// Promotions writes a preset and deletes the draft in one transaction; any
// failed CAS rolls both back with ErrConflict.
type Promotions interface {
	Promote(ctx context.Context, updated domain.Preset, baseVersion int64, owner kernel.OwnerID, tree kernel.TreeID, draftVersion int64) (domain.Preset, error)
	SaveAs(ctx context.Context, created domain.Preset, owner kernel.OwnerID, tree kernel.TreeID, draftVersion int64) (domain.Preset, error)
}

// SkillFile is one skill's SKILL.md content under the name its front
// matter declares (its directory's name when it declares none). BasePath is
// where the skill's directory lives for the model to resolve relative paths
// against, and Resources its files under scripts/, references/ and assets/
// relative to it; both are empty when the source has no such directory.
//
// Parsed, when non-nil, carries the cached parsed Skill so catalog reads
// avoid repeated YAML parsing. LoadResources, when non-nil, enumerates
// resource files lazily on activation or detail reads instead of during
// routine catalog scans.
type SkillFile struct {
	Name          domain.SkillName
	Content       []byte
	BasePath      string
	Resources     []string
	Parsed        *domain.Skill
	LoadResources func() []string
}

// ResolveResources returns the skill's resource file paths relative to
// BasePath, calling LoadResources on demand when Resources was not eagerly
// populated.
func (f SkillFile) ResolveResources() []string {
	if len(f.Resources) > 0 {
		return slices.Clone(f.Resources)
	}
	if f.LoadResources != nil {
		return f.LoadResources()
	}
	return nil
}

// GlobalSkills lists the deployment's local skill directories.
type GlobalSkills interface {
	List() []SkillFile
}

// UserSkills lists the current content of the owner's skills/ files; of
// two declaring one name, the later in the listing is the skill. A skill
// file that cannot be read is left out and its error returned beside the
// rest of the listing, so it is never mistaken for a missing skill. A nil
// UserSkills is treated as an empty catalog with zero I/O.
type UserSkills interface {
	List(ctx context.Context, owner kernel.OwnerID) ([]SkillFile, error)
}

// ModelCatalog is model's Catalog: the capabilities of a model visible to
// owner. An invisible model is model's error, passed through.
type ModelCatalog interface {
	Capabilities(ctx context.Context, owner kernel.OwnerID, m modeldomain.ModelID) (modelapp.Capabilities, error)
}

// ToolGroups checks group names against the tools registry; an unknown
// group is the registry's ErrUnknownToolGroup, passed through.
type ToolGroups interface {
	KnownGroups(groups []string) error
}
