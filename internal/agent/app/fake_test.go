package app

import (
	"context"
	"errors"
	"reflect"
	"slices"

	"github.com/mochyai/mochy/internal/agent/domain"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

var errUnknownModel = errors.New("fake: unknown model")
var errUnknownGroup = errors.New("fake: unknown tool group")

type presetKey struct {
	owner kernel.OwnerID
	id    domain.PresetID
}

type draftKey struct {
	owner kernel.OwnerID
	tree  kernel.TreeID
}

type world struct {
	presets map[presetKey]domain.PresetSnapshot
	pos     map[presetKey]int64
	drafts  map[draftKey]domain.DraftSnapshot
}

func newWorld() *world {
	return &world{
		presets: map[presetKey]domain.PresetSnapshot{},
		pos:     map[presetKey]int64{},
		drafts:  map[draftKey]domain.DraftSnapshot{},
	}
}

func (w *world) restore(k presetKey) (domain.Preset, error) {
	p, err := domain.RestorePreset(w.presets[k])
	return p.AtPosition(w.pos[k]), err
}

type fakePresets struct{ w *world }

func (f fakePresets) Get(_ context.Context, o kernel.OwnerID, id domain.PresetID) (domain.Preset, error) {
	if _, ok := f.w.presets[presetKey{o, id}]; !ok {
		return domain.Preset{}, domain.ErrPresetNotFound
	}
	return f.w.restore(presetKey{o, id})
}

func (f fakePresets) List(_ context.Context, o kernel.OwnerID) ([]domain.Preset, error) {
	var out []domain.Preset
	for k := range f.w.presets {
		if k.owner == o {
			p, _ := f.w.restore(k)
			out = append(out, p)
		}
	}
	return out, nil
}

func (f fakePresets) ListAt(_ store.Snapshot, o kernel.OwnerID) ([]domain.Preset, error) {
	return f.List(context.Background(), o)
}

func (f fakePresets) Create(_ context.Context, p domain.Preset) (domain.Preset, error) {
	return f.w.create(p)
}

func (w *world) create(p domain.Preset) (domain.Preset, error) {
	k := presetKey{p.Owner(), p.ID()}
	if cur, ok := w.presets[k]; ok {
		if reflect.DeepEqual(cur.Spec, p.Spec()) {
			return w.restore(k)
		}
		return domain.Preset{}, domain.ErrConflict
	}
	for pk, s := range w.presets {
		if pk.owner == p.Owner() && s.Spec.Name == p.Spec().Name {
			return domain.Preset{}, domain.ErrNameTaken
		}
	}
	next := int64(0)
	for pk := range w.presets {
		if pk.owner == p.Owner() && w.pos[pk] >= next {
			next = w.pos[pk] + 1
		}
	}
	w.presets[k], w.pos[k] = p.Snapshot(), next
	return w.restore(k)
}

func (f fakePresets) Reorder(_ context.Context, o kernel.OwnerID, order []domain.PresetID) error {
	var cur []domain.PresetID
	for k := range f.w.presets {
		if k.owner == o {
			cur = append(cur, k.id)
		}
	}
	if err := domain.CheckOrder(cur, order); err != nil {
		return err
	}
	for i, id := range order {
		f.w.pos[presetKey{o, id}] = int64(i)
	}
	return nil
}

func (f fakePresets) Save(_ context.Context, o kernel.OwnerID, id domain.PresetID, expected int64, s domain.Spec) (domain.Preset, error) {
	return f.w.edit(presetKey{o, id}, expected, func(cur domain.Preset) (domain.Preset, error) {
		next, _, err := cur.Replace(s)
		return next, err
	})
}

func (f fakePresets) Patch(_ context.Context, o kernel.OwnerID, id domain.PresetID, expected int64, name *string, ov domain.PresetOverrides) (domain.Preset, error) {
	return f.w.edit(presetKey{o, id}, expected, func(cur domain.Preset) (domain.Preset, error) {
		next, _, err := cur.ApplyOverrides(ov, name)
		return next, err
	})
}

// edit applies apply to the stored row at expected, as the store does.
func (w *world) edit(k presetKey, expected int64, apply func(domain.Preset) (domain.Preset, error)) (domain.Preset, error) {
	if _, ok := w.presets[k]; !ok {
		return domain.Preset{}, domain.ErrPresetNotFound
	}
	cur, err := w.restore(k)
	if err != nil {
		return domain.Preset{}, err
	}
	if cur.Version() != expected {
		return domain.Preset{}, domain.ErrConflict
	}
	next, err := apply(cur)
	if err != nil {
		return domain.Preset{}, err
	}
	return w.save(next, expected)
}

func (w *world) save(p domain.Preset, expected int64) (domain.Preset, error) {
	k := presetKey{p.Owner(), p.ID()}
	cur, ok := w.presets[k]
	if !ok {
		return domain.Preset{}, domain.ErrPresetNotFound
	}
	if cur.Version != expected {
		return domain.Preset{}, domain.ErrConflict
	}
	for pk, s := range w.presets {
		if pk != k && pk.owner == p.Owner() && s.Spec.Name == p.Spec().Name {
			return domain.Preset{}, domain.ErrNameTaken
		}
	}
	w.presets[k] = p.Snapshot()
	return w.restore(k)
}

func (f fakePresets) Delete(_ context.Context, o kernel.OwnerID, id domain.PresetID, expected int64) error {
	cur, ok := f.w.presets[presetKey{o, id}]
	if !ok {
		return domain.ErrPresetNotFound
	}
	if cur.Version != expected {
		return domain.ErrConflict
	}
	delete(f.w.presets, presetKey{o, id})
	delete(f.w.pos, presetKey{o, id})
	return nil
}

type fakeDrafts struct{ w *world }

func (f fakeDrafts) Get(o kernel.OwnerID, t kernel.TreeID) (*domain.Draft, error) {
	s, ok := f.w.drafts[draftKey{o, t}]
	if !ok {
		return nil, nil
	}
	d, err := domain.RestoreDraft(s)
	return &d, err
}

func (f fakeDrafts) Save(d domain.Draft, expected int64) error {
	k := draftKey{d.Owner(), d.Tree()}
	cur, ok := f.w.drafts[k]
	switch {
	case expected == 0 && ok:
		return domain.ErrConflict
	case expected != 0 && !ok:
		return domain.ErrDraftNotFound
	case expected != 0 && cur.Version != expected:
		return domain.ErrConflict
	}
	f.w.drafts[k] = d.Snapshot()
	return nil
}

func (f fakeDrafts) Delete(o kernel.OwnerID, t kernel.TreeID, expected int64) error {
	cur, ok := f.w.drafts[draftKey{o, t}]
	if !ok {
		return domain.ErrDraftNotFound
	}
	if cur.Version != expected {
		return domain.ErrConflict
	}
	delete(f.w.drafts, draftKey{o, t})
	return nil
}

func (f fakeDrafts) DeleteTree(t kernel.TreeID) error {
	for k := range f.w.drafts {
		if k.tree == t {
			delete(f.w.drafts, k)
		}
	}
	return nil
}

// fakeAtomic is a Transactor that keeps fn's writes only when fn succeeds
// and refuses a Tx opened inside one, as the store does; its bind is the
// Binder.
type fakeAtomic struct{ w *world }

type fakeTx struct{ store.TxSeal }

func (fakeTx) OnCommit(func())       {}
func (fakeTx) Done() <-chan struct{} { return nil }

type inTx struct{}

func (a fakeAtomic) bind(store.Tx) Repos {
	return Repos{Drafts: fakeDrafts(a)}
}

func (a fakeAtomic) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	if ctx.Value(inTx{}) != nil {
		return store.ErrNestedTx
	}
	return a.w.atomically(func() error { return fn(context.WithValue(ctx, inTx{}, true), fakeTx{}) })
}

// atomically undoes every write fn made to the world when it fails.
func (w *world) atomically(fn func() error) error {
	presets, pos, drafts := maps(w.presets), maps(w.pos), maps(w.drafts)
	if err := fn(); err != nil {
		w.presets, w.pos, w.drafts = presets, pos, drafts
		return err
	}
	return nil
}

func maps[K comparable, V any](m map[K]V) map[K]V {
	out := make(map[K]V, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

type fakePromotions struct{ w *world }

func (f fakePromotions) Promote(_ context.Context, p domain.Preset, baseVersion int64, o kernel.OwnerID, t kernel.TreeID, dv int64) (domain.Preset, error) {
	var stored domain.Preset
	err := f.w.atomically(func() (err error) {
		if err = f.dropDraft(o, t, dv); err != nil {
			return err
		}
		stored, err = f.w.save(p, baseVersion)
		return err
	})
	return stored, err
}

func (f fakePromotions) SaveAs(_ context.Context, p domain.Preset, o kernel.OwnerID, t kernel.TreeID, dv int64) (domain.Preset, error) {
	var stored domain.Preset
	err := f.w.atomically(func() (err error) {
		if err = f.dropDraft(o, t, dv); err != nil {
			return err
		}
		stored, err = f.w.create(p)
		return err
	})
	return stored, err
}

func (f fakePromotions) dropDraft(o kernel.OwnerID, t kernel.TreeID, dv int64) error {
	cur, ok := f.w.drafts[draftKey{o, t}]
	switch {
	case !ok:
		return domain.ErrDraftNotFound
	case cur.Version != dv:
		return domain.ErrConflict
	}
	delete(f.w.drafts, draftKey{o, t})
	return nil
}

// fakeSaveAs is the store SaveDraftAs sees: promotions plus preset reads.
type fakeSaveAs struct {
	fakePresets
	fakePromotions
}

type fakeGlobal map[domain.SkillName]string

func (g fakeGlobal) List() []SkillFile {
	var out []SkillFile
	for n, c := range g {
		out = append(out, SkillFile{Name: n, Content: []byte(c)})
	}
	return out
}

type fakeUser map[kernel.OwnerID]map[domain.SkillName]string

func (u fakeUser) List(_ context.Context, o kernel.OwnerID) ([]SkillFile, error) {
	return fakeGlobal(u[o]).List(), nil
}

type fakeModels map[domain.CatalogModelID]domain.ModelCaps

func (m fakeModels) Capabilities(_ context.Context, _ kernel.OwnerID, id modeldomain.ModelID) (modelapp.Capabilities, error) {
	c, ok := m[domain.CatalogModelID(id)]
	if !ok {
		return modelapp.Capabilities{}, errUnknownModel
	}
	return modelCaps(c), nil
}

// modelCaps is c as model's catalog reports it.
func modelCaps(c domain.ModelCaps) modelapp.Capabilities {
	var out modelapp.Capabilities
	out.Thinking.Levels, out.Thinking.Default = c.ThinkingLevels, c.ThinkingDefault
	return out
}

// fakeTrees is conversation's trees by owner; a tree it lacks is missing.
type fakeTrees map[kernel.TreeID]kernel.OwnerID

func (f fakeTrees) TreeOwner(_ context.Context, t kernel.TreeID) (kernel.OwnerID, error) {
	o, ok := f[t]
	if !ok {
		return "", convdomain.ErrTreeNotFound
	}
	return o, nil
}

type fakeGroups []string

func (g fakeGroups) KnownGroups(groups []string) error {
	for _, x := range groups {
		if !slices.Contains(g, x) {
			return errUnknownGroup
		}
	}
	return nil
}
