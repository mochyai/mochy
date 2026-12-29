package app

import (
	"context"
	"iter"
	"sync"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

// fakeChannels is a version-CAS ChannelRepo over snapshots.
type fakeChannels struct {
	mu   sync.Mutex
	rows map[domain.ChannelID]domain.ChannelSnapshot
}

func newFakeChannels() *fakeChannels {
	return &fakeChannels{rows: map[domain.ChannelID]domain.ChannelSnapshot{}}
}

func (f *fakeChannels) Get(_ context.Context, scope domain.Scope, id domain.ChannelID) (*domain.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[id]
	if !ok || s.Scope != scope {
		return nil, ErrNotFound
	}
	return domain.RestoreChannel(s), nil
}

func (f *fakeChannels) GetVisible(_ context.Context, owner kernel.OwnerID, id domain.ChannelID) (*domain.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[id]
	if !ok || !s.Scope.VisibleTo(owner) {
		return nil, ErrNotFound
	}
	return domain.RestoreChannel(s), nil
}

func (f *fakeChannels) List(_ context.Context, scope domain.Scope) ([]*domain.Channel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []*domain.Channel
	for _, s := range f.rows {
		if s.Scope == scope {
			out = append(out, domain.RestoreChannel(s))
		}
	}
	return out, nil
}

func (f *fakeChannels) SealedKeys(context.Context) iter.Seq2[SealedKey, error] {
	return func(yield func(SealedKey, error) bool) {
		f.mu.Lock()
		var keys []SealedKey
		for _, s := range f.rows {
			if s.Cred.Ref.Kind == domain.RefSealed {
				c := domain.RestoreChannel(s)
				keys = append(keys, SealedKey{Binding: c.CredBinding(), Ref: s.Cred.Ref})
			}
		}
		f.mu.Unlock()
		for _, k := range keys {
			if !yield(k, nil) {
				return
			}
		}
	}
}

func (f *fakeChannels) Save(_ context.Context, c *domain.Channel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.rows[c.ID()]
	if (c.Version() == 0 && ok) || (c.Version() != 0 && (!ok || cur.Version != c.Version())) {
		return ErrConflict
	}
	if c.State() == domain.StateDeleted {
		delete(f.rows, c.ID())
	} else {
		s := c.Snapshot()
		if ok && !c.BalanceAdapterDirty() {
			s.BalanceAdapter = cur.BalanceAdapter
		}
		s.Version++
		f.rows[c.ID()] = s
	}
	c.MarkSaved()
	return nil
}

func (f *fakeChannels) SetBalanceAdapter(_ context.Context, scope domain.Scope, id domain.ChannelID, version int, adapter string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[id]
	if !ok || s.Scope != scope || s.Version != version || s.BalanceAdapter != "" {
		return nil
	}
	s.BalanceAdapter = adapter
	f.rows[id] = s
	return nil
}

// fakeCatalog is a version-CAS CatalogRepo over snapshots.
type fakeCatalog struct {
	mu   sync.Mutex
	rows map[domain.ModelID]domain.CatalogModelSnapshot
}

func newFakeCatalog() *fakeCatalog {
	return &fakeCatalog{rows: map[domain.ModelID]domain.CatalogModelSnapshot{}}
}

func (f *fakeCatalog) Get(_ context.Context, scope domain.Scope, id domain.ModelID) (*domain.CatalogModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[id]
	if !ok || s.Scope != scope {
		return nil, ErrNotFound
	}
	return domain.RestoreCatalogModel(s), nil
}

func (f *fakeCatalog) GetByKey(_ context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, s := range f.rows {
		if s.Scope == scope && s.ClientKey == key {
			return domain.RestoreCatalogModel(s), nil
		}
	}
	return nil, ErrNotFound
}

func (f *fakeCatalog) GetVisible(_ context.Context, owner kernel.OwnerID, id domain.ModelID) (*domain.CatalogModel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[id]
	if !ok || !s.Scope.VisibleTo(owner) {
		return nil, ErrNotFound
	}
	return domain.RestoreCatalogModel(s), nil
}

func (f *fakeCatalog) Save(_ context.Context, m *domain.CatalogModel) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	cur, ok := f.rows[m.ID()]
	if (m.Version() == 0 && ok) || (m.Version() != 0 && (!ok || cur.Version != m.Version())) {
		return ErrConflict
	}
	s := m.Snapshot()
	s.Version++
	f.rows[m.ID()] = s
	m.MarkSaved()
	return nil
}

func (f *fakeCatalog) Delete(_ context.Context, scope domain.Scope, id domain.ModelID, version int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.rows[id]
	if !ok || s.Scope != scope {
		return nil
	}
	if s.Version != version {
		return ErrConflict
	}
	delete(f.rows, id)
	return nil
}
