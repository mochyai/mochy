package domain

import (
	"fmt"
	"slices"
	"strings"
)

// BindingRef names one binding: a channel under one upstream name.
type BindingRef struct {
	Channel  ChannelID
	Upstream string
}

func (b ModelBinding) Ref() BindingRef { return BindingRef{Channel: b.Channel, Upstream: b.Upstream} }

// Priority is a model's own channel order. When Enabled, the listed
// bindings go first in list order and the rest follow the owner's global
// channel order; entries naming no binding are skipped at resolution.
type Priority struct {
	Enabled bool
	Order   []BindingRef
}

// Configured reports whether the user ever set a priority, which keeps a
// model through a catalog reset.
func (p Priority) Configured() bool { return p.Enabled || len(p.Order) > 0 }

func (p Priority) clone() Priority {
	p.Order = slices.Clone(p.Order)
	return p
}

// Rename sets the display name, any text, empty too: the old update
// assigned what it was given (model_handler.go:180-182), as Channel.Rename
// does; only the old create required a name.
func (m *CatalogModel) Rename(name string) {
	m.name = name
	m.record()
}

// SetDescription sets the display text the old catalog showed; "" clears it.
func (m *CatalogModel) SetDescription(d string) {
	m.desc = d
	m.record()
}

// SetContextWindow sets the model's context window in tokens; 0 clears it to
// unknown. It is the single source of truth shared with Capabilities.Limits.
func (m *CatalogModel) SetContextWindow(n int) error {
	return m.SetContextLimits(&n, nil, nil, nil)
}

// SetCompactionThreshold sets the proactive compaction threshold override:
// 0 uses the automatic formula, and a positive integer sets a custom threshold.
func (m *CatalogModel) SetCompactionThreshold(t int) error {
	return m.SetContextLimits(nil, nil, &t, nil)
}

// SetContextLimits updates window, maxOutput, compaction threshold, and
// compaction mode together so narrowing a window while lowering or resetting
// the threshold succeeds in one validation pass. Nil pointers leave the
// corresponding field unchanged. Silent maxOutput values larger than a known
// window are clamped down to it.
func (m *CatalogModel) SetContextLimits(window, maxOutput, compaction *int, mode *CompactionMode) error {
	nextW := m.caps.Limits.ContextWindow
	if window != nil {
		if *window < 0 {
			return fmt.Errorf("%w: %d", ErrInvalidWindow, *window)
		}
		nextW = *window
	}
	nextO := m.caps.Limits.MaxOutput
	if maxOutput != nil {
		if *maxOutput < 0 {
			return fmt.Errorf("%w: limits", ErrInvalidCapabilities)
		}
		nextO = *maxOutput
	}
	if nextW > 0 && nextO > nextW {
		nextO = nextW
	}
	inMode := m.CompactionMode()
	inC := m.compaction
	switch {
	case mode != nil:
		inMode = *mode
		if compaction != nil {
			inC = *compaction
		}
	case compaction != nil:
		inMode = ""
		inC = *compaction
	}
	normMode, normC, err := NormalizeCompaction(inMode, inC, nextW)
	if err != nil {
		return err
	}
	m.caps.Limits.ContextWindow = nextW
	m.caps.Limits.MaxOutput = nextO
	m.compactionMode = normMode
	m.compaction = normC
	m.record()
	return nil
}

// SetReferenceModel sets the optional built-in preset model id used to inherit
// sweet-spot compaction threshold, thinking ladder, and instruction templates.
func (m *CatalogModel) SetReferenceModel(ref string) {
	m.referenceModel = strings.TrimSpace(ref)
	m.record()
}

// SetInstructions sets optional per-model supplemental developer instructions.
func (m *CatalogModel) SetInstructions(s string) {
	m.instructions = strings.TrimSpace(s)
	m.record()
}

func (m *CatalogModel) SetPriority(p Priority) {
	m.priority = p.clone()
	m.record()
}

// SetClientKey sets the per-owner key the old frontend addresses the model
// by; uniqueness is the repository's.
func (m *CatalogModel) SetClientKey(k string) error {
	k, err := ParseClientKey(k)
	if err != nil {
		return err
	}
	m.clientKey = k
	m.record()
	return nil
}

// Routed reports whether the model carries routing a reset must keep:
// a binding or a configured priority.
func (m *CatalogModel) Routed() bool { return len(m.bindings) > 0 || m.priority.Configured() }

// MarkUserCreated marks the model as explicitly created by the owner rather
// than seeded from deployment defaults.
func (m *CatalogModel) MarkUserCreated() {
	if !m.userCreated {
		m.userCreated = true
		m.record()
	}
}

// Personal reports whether the owner created or bound this catalog model.
func (m *CatalogModel) Personal() bool { return m.userCreated || len(m.bindings) > 0 }

// ClaimAsUserCreated converts a hidden deployment-seeded row into an
// owner-created catalog model while preserving its row ID and CAS version.
func (m *CatalogModel) ClaimAsUserCreated(src *CatalogModel) error {
	if src == nil {
		return ErrInvalidCapabilities
	}
	if err := src.caps.validate(); err != nil {
		return err
	}
	m.name = src.name
	m.desc = src.desc
	m.caps = src.caps.clone()
	m.compaction = src.compaction
	m.compactionMode = src.compactionMode
	m.referenceModel = src.referenceModel
	m.instructions = src.instructions
	m.priority = src.priority.clone()
	m.bindings = nil
	m.userCreated = true
	m.record()
	return nil
}

// CatalogModelSnapshot is the stored form of a CatalogModel. Context window
// and max output live solely in Caps.Limits.
type CatalogModelSnapshot struct {
	ID ModelID
	// ClientKey "" restores as the id.
	ClientKey           string
	Scope               Scope
	Name                string
	Description         string
	CompactionThreshold int
	CompactionMode      CompactionMode
	ReferenceModel      string
	Instructions        string
	UserCreated         bool
	Bindings            []ModelBinding
	Priority            Priority
	Caps                Capabilities
	Version             int
}

func RestoreCatalogModel(s CatalogModelSnapshot) *CatalogModel {
	key := s.ClientKey
	if key == "" {
		key = string(s.ID)
	}
	return &CatalogModel{id: s.ID, scope: s.Scope, clientKey: key, name: s.Name, desc: s.Description,
		bindings: slices.Clone(s.Bindings), priority: s.Priority.clone(), caps: s.Caps.clone(),
		compaction: s.CompactionThreshold, compactionMode: s.CompactionMode,
		referenceModel: s.ReferenceModel, instructions: s.Instructions, userCreated: s.UserCreated, version: s.Version}
}

func (m *CatalogModel) Snapshot() CatalogModelSnapshot {
	return CatalogModelSnapshot{ID: m.id, ClientKey: m.clientKey, Scope: m.scope, Name: m.name,
		Description: m.desc, CompactionThreshold: m.compaction, CompactionMode: m.compactionMode,
		ReferenceModel: m.referenceModel, Instructions: m.instructions, UserCreated: m.userCreated,
		Bindings: slices.Clone(m.bindings), Priority: m.priority.clone(), Caps: m.caps.clone(), Version: m.version}
}

func (m *CatalogModel) ID() ModelID              { return m.id }
func (m *CatalogModel) ClientKey() string        { return m.clientKey }
func (m *CatalogModel) Scope() Scope             { return m.scope }
func (m *CatalogModel) Name() string             { return m.name }
func (m *CatalogModel) Description() string      { return m.desc }
func (m *CatalogModel) ContextWindow() int       { return m.caps.Limits.ContextWindow }
func (m *CatalogModel) MaxOutput() int           { return m.caps.Limits.MaxOutput }
func (m *CatalogModel) CompactionThreshold() int { return m.compaction }
func (m *CatalogModel) CompactionMode() CompactionMode {
	return NormalizedCompactionMode(m.compactionMode, m.compaction)
}
func (m *CatalogModel) ReferenceModel() string { return m.referenceModel }
func (m *CatalogModel) Instructions() string   { return m.instructions }
func (m *CatalogModel) UserCreated() bool      { return m.userCreated }

func (m *CatalogModel) EffectiveCompactionThreshold(b ModelBundle) int {
	_, _, eff := b.CompactionThresholds(m.clientKey, m.referenceModel, m.compactionMode, m.compaction, m.caps.Limits.ContextWindow, m.caps.Limits.MaxOutput)
	return eff
}
func (m *CatalogModel) Bindings() []ModelBinding { return slices.Clone(m.bindings) }
func (m *CatalogModel) Priority() Priority       { return m.priority.clone() }
func (m *CatalogModel) Capabilities() Capabilities {
	return m.caps.clone()
}
func (m *CatalogModel) Version() int    { return m.version }
func (m *CatalogModel) Events() []Event { return m.events }

func (m *CatalogModel) MarkSaved() {
	m.version++
	m.events = nil
}

// RenameBinding keeps the old slot even if a previously removed binding
// left a stale reference to the destination ahead of it.
func (p *Priority) RenameBinding(from BindingRef, upstream string) {
	to := BindingRef{Channel: from.Channel, Upstream: upstream}
	if from == to {
		return
	}
	p.Order = slices.DeleteFunc(p.Order, func(ref BindingRef) bool { return ref == to })
	for i, ref := range p.Order {
		if ref == from {
			p.Order[i] = to
		}
	}
}
