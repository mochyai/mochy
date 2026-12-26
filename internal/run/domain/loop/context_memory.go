package loop

import (
	"slices"

	"github.com/mochyai/mochy/internal/msg/wire"
)

// CurrentMemoryGuideVersion is the version of the foreground memory access
// guide stamped onto newly opened memory-enabled ContextEpochs. Pre-upgrade
// epochs (version 0, describing legacy file paths) rebake once to the current
// tool-based guide on their next Agent turn.
const CurrentMemoryGuideVersion = 1

// MemoryScope is the normalized memory configuration pinned to a ContextEpoch.
// When Enabled is false, Sections, ReadOnly, and GuideVersion are always zero
// so tool or preset switches while memory is off never trigger a spurious Epoch
// re-bake.
type MemoryScope struct {
	Enabled      bool
	Sections     []string
	ReadOnly     bool
	GuideVersion int
}

// NewMemoryScope builds a MemoryScope in canonical form: zero when disabled,
// sorted and deduplicated sections with CurrentMemoryGuideVersion when enabled.
func NewMemoryScope(enabled bool, sections []string, readOnly bool) MemoryScope {
	return newMemoryScope(enabled, sections, readOnly, CurrentMemoryGuideVersion)
}

func newMemoryScope(enabled bool, sections []string, readOnly bool, guideVersion int) MemoryScope {
	if !enabled {
		return MemoryScope{}
	}
	return MemoryScope{
		Enabled:      true,
		Sections:     normalizeSections(sections),
		ReadOnly:     readOnly,
		GuideVersion: guideVersion,
	}
}

// Equal reports whether two normalized MemoryScopes are equal.
func (s MemoryScope) Equal(other MemoryScope) bool {
	return s.Enabled == other.Enabled &&
		s.ReadOnly == other.ReadOnly &&
		s.GuideVersion == other.GuideVersion &&
		slices.Equal(s.Sections, other.Sections)
}

// ApplyTo writes a normalized MemoryScope onto env.
func (s MemoryScope) ApplyTo(env *wire.EnvState) {
	env.MemoryEnabled = s.Enabled
	env.MemorySections = slices.Clone(s.Sections)
	env.MemoryReadOnly = s.ReadOnly
	env.MemoryGuideVersion = s.GuideVersion
}

// EnvMemoryScope extracts the normalized MemoryScope stored on env.
func EnvMemoryScope(env wire.EnvState) MemoryScope {
	return newMemoryScope(env.MemoryEnabled, env.MemorySections, env.MemoryReadOnly, env.MemoryGuideVersion)
}

// EpochMemoryScope folds the MemoryScope an Epoch was opened for. Pre-field
// epochs without Env.MemoryEnabled are treated as enabled iff they hold
// non-empty MemoryFragments, so legacy memory-off epochs (even with
// MemoryReadOnly set) never re-bake on upgrade and legacy memory-on epochs
// carry GuideVersion 0 so their next Agent turn rebakes once to the current
// tool-based access guide.
func EpochMemoryScope(ep wire.ContextEpoch) MemoryScope {
	return newMemoryScope(ep.Env.MemoryEnabled || wire.EpochHasMemory(ep), ep.Env.MemorySections, ep.Env.MemoryReadOnly, ep.Env.MemoryGuideVersion)
}

// ResolveMemoryScope returns the normalized MemoryScope a run of mode opens or
// reconciles with. When memory is disabled it is always zero; on a chat run
// with memory enabled it inherits the folded epoch's sections, guide tier, and
// guide version (defaulting to writable with no pinned sections on turn 1).
func ResolveMemoryScope(mode string, folded FoldedState, enabled bool, sections []string, readOnly bool) MemoryScope {
	if !enabled {
		return MemoryScope{}
	}
	if mode == wire.ModeChat {
		gv := folded.Memory.GuideVersion
		if !folded.HasEpoch {
			gv = CurrentMemoryGuideVersion
		}
		return MemoryScope{
			Enabled:      true,
			Sections:     slices.Clone(folded.Memory.Sections),
			ReadOnly:     folded.Memory.ReadOnly,
			GuideVersion: gv,
		}
	}
	return NewMemoryScope(true, sections, readOnly)
}

// ScopeRebakePolicy triggers an Epoch re-bake when the active memory/storage
// scope changes: mounted cloud SpaceID switches, or (on non-chat runs) memory
// toggles on/off or its loaded sections, guide tier, or guide version change
// while enabled. Chat runs show no memory in their snapshots, so switching
// between agent and chat (or toggling memory settings while in chat) never
// opens a new epoch for memory scope alone.
func ScopeRebakePolicy(in RebakeInput) (string, bool) {
	prev, live := in.Folded.CloudSpace, in.Env.CloudSpace
	if in.Mode != wire.ModeChat && !in.Folded.Memory.Equal(EnvMemoryScope(in.Env)) {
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
