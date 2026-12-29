package httpapi

import (
	"cmp"
	"context"
	"iter"
	"slices"
	"sync"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
)

// call records one outbound port call reached by a real model/app use case.
type call struct {
	method string
	scope  domain.Scope
	owner  kernel.OwnerID
	arg    any
}

type recorder struct {
	mu    sync.Mutex
	calls []call
	err   error
}

func (r *recorder) saw(c call) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls = append(r.calls, c)
	return r.err
}

func (r *recorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.calls)
}

func (r *recorder) last() call {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls[len(r.calls)-1]
}

// memChannels is an in-memory version-CAS ChannelRepo.
type memChannels struct {
	recorder
	rows map[domain.ChannelID]domain.ChannelSnapshot
}

func newMemChannels() *memChannels {
	return &memChannels{rows: map[domain.ChannelID]domain.ChannelSnapshot{}}
}

func (m *memChannels) seed(s domain.ChannelSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[s.ID] = s
}

func (m *memChannels) Get(_ context.Context, scope domain.Scope, id domain.ChannelID) (*domain.Channel, error) {
	if err := m.saw(call{method: "Get", scope: scope, arg: id}); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[id]
	if !ok || s.Scope != scope {
		return nil, app.ErrNotFound
	}
	return domain.RestoreChannel(s), nil
}

func (m *memChannels) GetVisible(_ context.Context, owner kernel.OwnerID, id domain.ChannelID) (*domain.Channel, error) {
	if err := m.saw(call{method: "GetVisible", owner: owner, arg: id}); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[id]
	if !ok || !s.Scope.VisibleTo(owner) {
		return nil, app.ErrNotFound
	}
	return domain.RestoreChannel(s), nil
}

func (m *memChannels) List(_ context.Context, scope domain.Scope) ([]*domain.Channel, error) {
	if err := m.saw(call{method: "List", scope: scope}); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*domain.Channel
	for _, s := range m.rows {
		if s.Scope == scope {
			out = append(out, domain.RestoreChannel(s))
		}
	}
	// The stores list by name, then id.
	slices.SortFunc(out, func(a, b *domain.Channel) int {
		return cmp.Or(cmp.Compare(a.Name(), b.Name()), cmp.Compare(a.ID(), b.ID()))
	})
	return out, nil
}

func (m *memChannels) SealedKeys(context.Context) iter.Seq2[app.SealedKey, error] {
	return func(yield func(app.SealedKey, error) bool) {
		err := m.saw(call{method: "SealedKeys"})
		m.mu.Lock()
		var keys []app.SealedKey
		for _, s := range m.rows {
			if s.Cred.Ref.Kind == domain.RefSealed {
				c := domain.RestoreChannel(s)
				keys = append(keys, app.SealedKey{Binding: c.CredBinding(), Ref: s.Cred.Ref})
			}
		}
		m.mu.Unlock()
		if err != nil {
			yield(app.SealedKey{}, err)
			return
		}
		for _, k := range keys {
			if !yield(k, nil) {
				return
			}
		}
	}
}

func (m *memChannels) Save(_ context.Context, c *domain.Channel) error {
	s := c.Snapshot()
	if err := m.saw(call{method: "Save", scope: s.Scope, arg: [2]any{s.ID, s.Version}}); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.rows[s.ID]
	if (s.Version == 0 && ok) || (s.Version != 0 && (!ok || cur.Version != s.Version)) {
		return app.ErrConflict
	}
	if s.State == domain.StateDeleted {
		delete(m.rows, s.ID)
	} else {
		if ok && !c.BalanceAdapterDirty() {
			s.BalanceAdapter = cur.BalanceAdapter
		}
		s.Version++
		m.rows[s.ID] = s
	}
	c.MarkSaved()
	return nil
}

func (m *memChannels) SetBalanceAdapter(_ context.Context, scope domain.Scope, id domain.ChannelID, version int, adapter string) error {
	if err := m.saw(call{method: "SetBalanceAdapter", scope: scope, arg: [3]any{id, version, adapter}}); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[id]
	if !ok || s.Scope != scope || s.Version != version || s.BalanceAdapter != "" {
		return nil
	}
	s.BalanceAdapter = adapter
	m.rows[id] = s
	return nil
}

// memCatalog is an in-memory version-CAS CatalogRepo and ListingQuery.
type memCatalog struct {
	recorder
	rows map[domain.ModelID]domain.CatalogModelSnapshot
}

func newMemCatalog() *memCatalog {
	return &memCatalog{rows: map[domain.ModelID]domain.CatalogModelSnapshot{}}
}

func (m *memCatalog) seed(s domain.CatalogModelSnapshot) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.rows[s.ID] = s
}

func (m *memCatalog) Get(_ context.Context, scope domain.Scope, id domain.ModelID) (*domain.CatalogModel, error) {
	if err := m.saw(call{method: "Get", scope: scope, arg: id}); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[id]
	if !ok || s.Scope != scope {
		return nil, app.ErrNotFound
	}
	return domain.RestoreCatalogModel(s), nil
}

func (m *memCatalog) GetByKey(_ context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, s := range m.rows {
		if s.Scope == scope && s.ClientKey == key {
			return domain.RestoreCatalogModel(s), nil
		}
	}
	return nil, app.ErrNotFound
}

func (m *memCatalog) GetVisible(_ context.Context, owner kernel.OwnerID, id domain.ModelID) (*domain.CatalogModel, error) {
	if err := m.saw(call{method: "GetVisible", owner: owner, arg: id}); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[id]
	if !ok || !s.Scope.VisibleTo(owner) {
		return nil, app.ErrNotFound
	}
	return domain.RestoreCatalogModel(s), nil
}

func (m *memCatalog) Save(_ context.Context, mdl *domain.CatalogModel) error {
	s := mdl.Snapshot()
	if err := m.saw(call{method: "Save", scope: s.Scope, arg: s.ID}); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.rows[s.ID]
	if (s.Version == 0 && ok) || (s.Version != 0 && (!ok || cur.Version != s.Version)) {
		return app.ErrConflict
	}
	s.Version++
	m.rows[s.ID] = s
	mdl.MarkSaved()
	return nil
}

func (m *memCatalog) Delete(_ context.Context, scope domain.Scope, id domain.ModelID, version int) error {
	if err := m.saw(call{method: "Delete", scope: scope, arg: [2]any{id, version}}); err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.rows[id]
	if !ok || s.Scope != scope {
		return nil
	}
	if s.Version != version {
		return app.ErrConflict
	}
	delete(m.rows, id)
	return nil
}

func (m *memCatalog) Models(_ context.Context, owner kernel.OwnerID) ([]app.ModelEntry, error) {
	if err := m.saw(call{method: "Models", owner: owner}); err != nil {
		return nil, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []app.ModelEntry
	for _, s := range m.rows {
		if s.Scope.VisibleTo(owner) {
			out = append(out, app.ModelEntry{
				ID: s.ID, Key: s.ClientKey, Scope: s.Scope, Name: s.Name,
				Description: s.Description, ContextWindow: s.Caps.Limits.ContextWindow,
				MaxOutput: s.Caps.Limits.MaxOutput, CompactionThreshold: s.CompactionThreshold,
				CompactionMode: s.CompactionMode, ReferenceModel: s.ReferenceModel, Instructions: s.Instructions,
				Bindings: s.Bindings, Priority: s.Priority, Caps: s.Caps, Version: s.Version,
			})
		}
	}
	// A listing has an order; by id keeps the rows and their positions stable.
	slices.SortFunc(out, func(a, b app.ModelEntry) int { return cmp.Compare(a.ID, b.ID) })
	return out, nil
}

func (m *memCatalog) Keys(_ context.Context, ids []domain.ModelID) (map[domain.ModelID]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[domain.ModelID]string{}
	for _, id := range ids {
		if s, ok := m.rows[id]; ok {
			out[id] = s.ClientKey
		}
	}
	return out, nil
}

// memRoutes implements app.RouteSource over memChannels and memCatalog.
type memRoutes struct {
	recorder
	channels *memChannels
	catalog  *memCatalog
	routes   map[kernel.BranchID]*domain.RouteState
}

func (r *memRoutes) Load(_ context.Context, owner kernel.OwnerID, model domain.ModelID, branch kernel.BranchID) (app.RouteInputs, error) {
	if err := r.saw(call{method: "Load", owner: owner, arg: [2]any{model, branch}}); err != nil {
		return app.RouteInputs{}, err
	}
	r.catalog.mu.Lock()
	ms, ok := r.catalog.rows[model]
	r.catalog.mu.Unlock()
	if !ok || !ms.Scope.VisibleTo(owner) {
		return app.RouteInputs{}, app.ErrNotFound
	}
	r.channels.mu.Lock()
	chans := map[domain.ChannelID]*domain.Channel{}
	for id, cs := range r.channels.rows {
		if cs.Scope.VisibleTo(owner) {
			chans[id] = domain.RestoreChannel(cs)
		}
	}
	r.channels.mu.Unlock()
	in := app.RouteInputs{Model: domain.RestoreCatalogModel(ms), Channels: chans, RoutingPolicy: domain.DefaultRoutingPolicy()}
	if branch != "" && r.routes != nil {
		in.Route = r.routes[branch]
	}
	return in, nil
}

// memSettings is an in-memory SettingsRepo for routing policy tests.
type memSettings struct {
	recorder
	policies map[kernel.OwnerID]domain.RoutingOverrides
	owner    map[kernel.OwnerID]app.OwnerSettings
}

func newMemSettings() *memSettings {
	return &memSettings{
		policies: map[kernel.OwnerID]domain.RoutingOverrides{},
		owner:    map[kernel.OwnerID]app.OwnerSettings{},
	}
}

func (m *memSettings) ReplaceBinding(_ context.Context, owner kernel.OwnerID, edit app.BindingEdit) error {
	return m.saw(call{method: "ReplaceBinding", owner: owner, arg: edit})
}
func (m *memSettings) ChannelByKey(context.Context, domain.Scope, string) (*domain.Channel, error) {
	return nil, app.ErrNotFound
}
func (m *memSettings) ModelByKey(context.Context, domain.Scope, string) (*domain.CatalogModel, error) {
	return nil, app.ErrNotFound
}
func (m *memSettings) ChannelOrder(context.Context, kernel.OwnerID, []string) ([]string, error) {
	return nil, nil
}
func (m *memSettings) SetChannelOrder(context.Context, kernel.OwnerID, []string, []string) error {
	return nil
}
func (m *memSettings) ReorderModels(context.Context, kernel.OwnerID, []string, []string) error {
	return nil
}
func (m *memSettings) ResetCatalog(context.Context, kernel.OwnerID,
	func([]*domain.CatalogModel) ([]*domain.CatalogModel, []*domain.CatalogModel, error)) error {
	return nil
}
func (m *memSettings) ResetChannels(context.Context, kernel.OwnerID, []*domain.Channel, []domain.ChannelID,
	[]app.ChannelModelBinding) error {
	return nil
}
func (m *memSettings) SetManualSwitchIn(store.Tx, kernel.OwnerID, bool) error { return nil }

func (m *memSettings) OwnerSettings(_ context.Context, owner kernel.OwnerID) (app.OwnerSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if st, ok := m.owner[owner]; ok {
		return st, nil
	}
	return control.DefaultOwnerSettings(), nil
}

func (m *memSettings) OwnerSettingsIn(_ store.Tx, owner kernel.OwnerID) (app.OwnerSettings, error) {
	return m.OwnerSettings(context.Background(), owner)
}

func (m *memSettings) UpdateOwnerSettings(_ context.Context, owner kernel.OwnerID, patch app.OwnerSettingsPatch) (app.OwnerSettings, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.owner[owner]
	if !ok {
		cur = control.DefaultOwnerSettings()
	}
	if patch.ManualChannelSwitch != nil {
		cur.ManualChannelSwitch = *patch.ManualChannelSwitch
	}
	if patch.DefaultImageModel != nil {
		cur.DefaultImageModel = *patch.DefaultImageModel
	}
	if patch.TitleSummaryEnabled != nil {
		cur.TitleSummaryEnabled = *patch.TitleSummaryEnabled
	}
	if patch.TitleSummaryModel != nil {
		cur.TitleSummaryModel = *patch.TitleSummaryModel
	}
	m.owner[owner] = cur
	return cur, nil
}

func (m *memSettings) RoutingPolicy(_ context.Context, owner kernel.OwnerID) (domain.RoutingOverrides, error) {
	if err := m.saw(call{method: "RoutingPolicy", owner: owner}); err != nil {
		return domain.RoutingOverrides{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.policies[owner], nil
}

func (m *memSettings) UpdateRoutingPolicy(_ context.Context, owner kernel.OwnerID,
	update func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error)) (domain.RoutingOverrides, error) {
	if err := m.saw(call{method: "UpdateRoutingPolicy", owner: owner}); err != nil {
		return domain.RoutingOverrides{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	next, err := update(m.policies[owner])
	if err != nil {
		return domain.RoutingOverrides{}, err
	}
	m.policies[owner] = next
	return next, nil
}

type readySender struct{}

func (readySender) Ready(context.Context, egress.Target) egress.Readiness {
	return egress.Readiness{OK: true}
}

func (readySender) Send(context.Context, egress.Target, egress.Request) (*egress.Response, error) {
	return nil, nil
}

// memReader implements app.ChannelReader for Probe tests.
type memReader struct {
	recorder
	models []domain.ChannelModel
}

func (r *memReader) Probe(_ context.Context, c app.ProbeChannel) domain.ProbeResult {
	_ = r.saw(call{method: "Probe", scope: c.Channel.Scope(), arg: c.Channel.ID()})
	return domain.ProbeResult{Models: r.models}
}

func (r *memReader) Balance(_ context.Context, _ app.ProbeChannel) (*domain.ChannelBalance, string, error) {
	return nil, "", domain.ErrNoBalance
}

// envCreds resolves RefEnv credentials in tests.
type envCreds struct{}

func (envCreds) Resolve(_ context.Context, _ domain.Binding, ref domain.CredentialRef) (kernel.Secret, error) {
	return kernel.NewSecret("env-" + string(ref.Payload)), nil
}
