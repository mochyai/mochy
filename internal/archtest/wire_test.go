package archtest

import "testing"

// The composition-root rule (arch-round2 3.2): host and cmd construct and
// wire; no type of theirs, exported or not, implements an interface a
// context declares.
func TestWireHoldsNoAdapters(t *testing.T) {
	t.Parallel()
	banTyped(t, adapters)
}
