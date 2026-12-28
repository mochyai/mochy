package loop

import (
	"slices"

	"github.com/mochyai/mochy/internal/msg/wire"
)

// MemoryScope is the normalized memory configuration pinned to a ContextEpoch.
// When Enabled is false, Sections and ReadOnly are always zero so tool or
// preset switches while memory is off never trigger a spurious Epoch re-bake.
type MemoryScope struct {
	Enabled  bool
	Sections []string
	ReadOnly bool
}

// NewMemoryScope builds a MemoryScope in canonical form: zero when disabled,
// sorted and deduplicated sections when enabled.
func NewMemoryScope(enabled bool, sections []string, readOnly bool) MemoryScope {
	if !enabled {
		return MemoryScope{}
	}
	return MemoryScope{
		Enabled:  true,
		Sections: normalizeSections(sections),
		ReadOnly: readOnly,
	}
}

// Equal reports whether two normalized MemoryScopes are equal.
func (s MemoryScope) Equal(other MemoryScope) bool {
	return s.Enabled == other.Enabled &&
		s.ReadOnly == other.ReadOnly &&
		slices.Equal(s.Sections, other.Sections)
}

// ApplyTo writes a normalized MemoryScope onto env.
func (s MemoryScope) ApplyTo(env *wire.EnvState) {
	env.MemoryEnabled = s.Enabled
	env.MemorySections = slices.Clone(s.Sections)
	env.MemoryReadOnly = s.ReadOnly
}

// EnvMemoryScope extracts the normalized MemoryScope stored on env.
func EnvMemoryScope(env wire.EnvState) MemoryScope {
	return NewMemoryScope(env.MemoryEnabled, env.MemorySections, env.MemoryReadOnly)
}

// EpochMemoryScope folds the MemoryScope an Epoch was opened for. Pre-field
// epochs without Env.MemoryEnabled are treated as enabled iff they hold
// non-empty MemoryFragments.
func EpochMemoryScope(ep wire.ContextEpoch) MemoryScope {
	return NewMemoryScope(ep.Env.MemoryEnabled || wire.EpochHasMemory(ep), ep.Env.MemorySections, ep.Env.MemoryReadOnly)
}

// ResolveMemoryScope returns the normalized MemoryScope a run of mode opens or
// reconciles with. When memory is disabled it is always zero; on a chat run
// with memory enabled it inherits the folded epoch's sections and guide tier
// (defaulting to writable with no pinned sections on turn 1).
func ResolveMemoryScope(mode string, folded FoldedState, enabled bool, sections []string, readOnly bool) MemoryScope {
	if !enabled {
		return MemoryScope{}
	}
	if mode == wire.ModeChat {
		return MemoryScope{
			Enabled:  true,
			Sections: slices.Clone(folded.Memory.Sections),
			ReadOnly: folded.Memory.ReadOnly,
		}
	}
	return NewMemoryScope(true, sections, readOnly)
}

// ScopeRebakePolicy triggers an Epoch re-bake when the active memory/storage
// scope changes: HostScope changes, mounted cloud SpaceID switches, or (on
// non-chat runs) memory toggles on/off, its loaded sections or guide tier
// change while enabled, or its reset anchor is stale. Chat runs show no memory
// in their snapshots, so switching between agent and chat (or toggling memory
// settings while in chat) never opens a new epoch for memory scope alone.
func ScopeRebakePolicy(in RebakeInput) (string, bool) {
	prev, live := in.Folded.CloudSpace, in.Env.CloudSpace
	if prev.HostScope != live.HostScope {
		return "memory_scope_changed", true
	}
	if in.Mode != wire.ModeChat && (in.StaleMemoryEpoch || !in.Folded.Memory.Equal(EnvMemoryScope(in.Env))) {
		return "memory_scope_changed", true
	}
	if live.Available && live.SpaceID != "" && prev.LastSpaceID != "" && prev.LastSpaceID != live.SpaceID {
		return "memory_scope_changed", true
	}
	return "", false
}

// normalizeSections is a set of memory sections in its one form: sorted,
// each once, nil for none.
func normalizeSections(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := slices.Clone(in)
	slices.Sort(out)
	return slices.Compact(out)
}
