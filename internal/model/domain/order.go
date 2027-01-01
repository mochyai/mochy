package domain

import (
	"cmp"
	"slices"
)

// TryOrder returns the bindings of m (together with any deployment system
// bindings) in the order resolution tries them.
//
// First, owner and system bindings are ordered by order, the owner's global
// channel order: placed channels come first in order, unplaced owner channels
// follow in binding order, and unplaced system channels come last in their
// configured order.
//
// Second, when the model's priority is enabled and non-empty, each listed
// binding (owner or system) moves to the front in list order, and any unlisted
// bindings follow in their global order. System channels are published to
// clients under the model's client key rather than their internal upstream
// name, so a priority entry for a system channel whose upstream is empty or
// equals the model's client key matches all remaining system bindings of that
// channel in their global order; an entry naming a specific upstream matches
// only that binding.
func (m *CatalogModel) TryOrder(order []ChannelID, system ...ModelBinding) []ModelBinding {
	rest := make([]ModelBinding, 0, len(m.bindings)+len(system))
	rest = append(rest, m.bindings...)
	rest = append(rest, system...)
	rank := func(ch ChannelID) int {
		if i := slices.Index(order, ch); i >= 0 {
			return i
		}
		return len(order)
	}
	slices.SortStableFunc(rest, func(a, b ModelBinding) int {
		return cmp.Compare(rank(a.Channel), rank(b.Channel))
	})
	if !m.priority.Enabled || len(m.priority.Order) == 0 {
		return rest
	}
	isSystem := func(ch ChannelID) bool {
		return slices.ContainsFunc(system, func(b ModelBinding) bool { return b.Channel == ch })
	}
	first := make([]ModelBinding, 0, len(rest))
	for _, ref := range m.priority.Order {
		matchChannel := (ref.Upstream == "" || ref.Upstream == m.clientKey) && isSystem(ref.Channel)
		kept := rest[:0]
		for _, b := range rest {
			if b.Ref() == ref || (matchChannel && b.Channel == ref.Channel) {
				first = append(first, b)
			} else {
				kept = append(kept, b)
			}
		}
		rest = kept
	}
	return append(first, rest...)
}

// CheckPermutation reports whether got lists exactly the ids of want, each
// once, in any order.
func CheckPermutation[T comparable](want, got []T) bool {
	if len(want) != len(got) {
		return false
	}
	for i, id := range got {
		if !slices.Contains(want, id) || slices.Contains(got[:i], id) {
			return false
		}
	}
	return true
}
