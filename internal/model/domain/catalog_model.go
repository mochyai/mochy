package domain

import (
	"slices"
)

// CatalogModel is a model users pick, served by an ordered list of channel
// bindings: the index is the tie-break priority. One channel may serve the
// model under several upstream names; a (channel, upstream) pair appears
// at most once.
type CatalogModel struct {
	id             ModelID
	scope          Scope
	clientKey      string
	name           string
	desc           string
	bindings       []ModelBinding
	priority       Priority
	caps           Capabilities
	compaction     int
	compactionMode CompactionMode
	referenceModel string
	instructions   string
	userCreated    bool
	version        int
	events         []Event
}

func NewCatalogModel(id ModelID, scope Scope, name string, caps Capabilities) (*CatalogModel, error) {
	if !scope.Valid() {
		return nil, ErrInvalidScope
	}
	if err := caps.validate(); err != nil {
		return nil, err
	}
	m := &CatalogModel{id: id, scope: scope, clientKey: string(id), name: name, caps: caps.clone()}
	m.record()
	return m, nil
}

// Bind appends b at the lowest priority; chScope is the bound channel's
// scope and chFormats, when given, its supported formats.
func (m *CatalogModel) Bind(b ModelBinding, chScope Scope, chFormats ...Format) error {
	if !CanBind(m.scope, chScope) {
		return ErrScopeMismatch
	}
	if b.Upstream == "" {
		return ErrInvalidUpstream
	}
	if len(chFormats) > 0 && !b.Formats.SubsetOf(chFormats) {
		return ErrBindingFormatsNotSubset
	}
	if m.indexOfRef(b.Ref()) >= 0 {
		return ErrDuplicateBinding
	}
	m.bindings = append(m.bindings, b)
	m.record()
	if len(chFormats) > 0 && b.Formats != 0 {
		m.events = append(m.events, BindingFormatsChecked{Channel: b.Channel, Formats: b.Formats})
	}
	return nil
}

// Unbind removes every binding of ch.
func (m *CatalogModel) Unbind(ch ChannelID) error {
	if m.indexOf(ch) < 0 {
		return ErrBindingNotFound
	}
	m.bindings = slices.DeleteFunc(m.bindings, func(b ModelBinding) bool { return b.Channel == ch })
	m.record()
	return nil
}

// UnbindUpstream removes the one binding of ch under upstream; the
// channel's other upstream names stay.
func (m *CatalogModel) UnbindUpstream(ref BindingRef) error {
	i := m.indexOfRef(ref)
	if i < 0 {
		return ErrBindingNotFound
	}
	m.bindings = slices.Delete(m.bindings, i, i+1)
	m.record()
	return nil
}

// SetBindingFormats sets the format subset of one binding; the zero set
// means all of the channel's formats.
func (m *CatalogModel) SetBindingFormats(ref BindingRef, fs FormatSet, chFormats ...Format) error {
	i := m.indexOfRef(ref)
	if i < 0 {
		return ErrBindingNotFound
	}
	if len(chFormats) > 0 && !fs.SubsetOf(chFormats) {
		return ErrBindingFormatsNotSubset
	}
	m.bindings[i].Formats = fs
	m.record()
	if len(chFormats) > 0 && fs != 0 {
		m.events = append(m.events, BindingFormatsChecked{Channel: ref.Channel, Formats: fs})
	}
	return nil
}

// Reorder sets the priority order; order must be a permutation of the
// distinct bound channels. Bindings of one channel keep their relative order.
func (m *CatalogModel) Reorder(order []ChannelID) error {
	var distinct []ChannelID
	for _, b := range m.bindings {
		if !slices.Contains(distinct, b.Channel) {
			distinct = append(distinct, b.Channel)
		}
	}
	if len(order) != len(distinct) {
		return ErrBadOrder
	}
	next := make([]ModelBinding, 0, len(m.bindings))
	for i, ch := range order {
		if !slices.Contains(distinct, ch) || slices.Contains(order[:i], ch) {
			return ErrBadOrder
		}
		for _, b := range m.bindings {
			if b.Channel == ch {
				next = append(next, b)
			}
		}
	}
	m.bindings = next
	m.record()
	return nil
}

// EffectiveCapabilities returns the model's capabilities with the read-time
// official image model overlay from b applied.
func (m *CatalogModel) EffectiveCapabilities(b ModelBundle) Capabilities {
	return b.EffectiveCapabilities(m.clientKey, m.caps)
}

// SetCapabilities does not touch thinking levels frozen by admitted runs;
// the next Bind moves such a level to the nearest one (ResolveThinking).
// Thinking is the ladder the model routes with, inheriting the reference
// model's official ladder in b when the model follows its family and its own
// key matches no family.
func (m *CatalogModel) Thinking(b ModelBundle) ThinkingSupport {
	if m.referenceModel == "" || !m.caps.Thinking.FollowsFamily() {
		return b.EffectiveThinkingFor(m.clientKey, m.caps)
	}
	if !m.EffectiveCapabilities(b).OutputsText() {
		return ThinkingSupport{}
	}
	if f, ok := b.FamilyFor(m.clientKey, m.referenceModel); ok {
		return ThinkingSupport{Levels: f.Official()}
	}
	return ThinkingSupport{}
}

func (m *CatalogModel) SetCapabilities(caps Capabilities) error {
	if err := caps.validate(); err != nil {
		return err
	}
	if err := ValidateCompactionThreshold(m.compaction, caps.Limits.ContextWindow); err != nil {
		return err
	}
	m.caps = caps.clone()
	m.record()
	return nil
}

func (m *CatalogModel) indexOf(ch ChannelID) int {
	return slices.IndexFunc(m.bindings, func(b ModelBinding) bool { return b.Channel == ch })
}

func (m *CatalogModel) indexOfRef(r BindingRef) int {
	return slices.IndexFunc(m.bindings, func(b ModelBinding) bool { return b.Ref() == r })
}

func (m *CatalogModel) record() {
	m.events = append(m.events, CatalogModelChanged{Model: m.id, Scope: m.scope, Version: m.version + 1})
}
