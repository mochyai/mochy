package archtest

import "testing"

// The composition-root rule (AGENTS.md red line 6): host and cmd construct and
// wire; no type of theirs, exported or not, implements an interface a
// context declares.
func TestWireHoldsNoAdapters(t *testing.T) {
	t.Parallel()
	sum, err := moduleTypedSummary()
	if err != nil {
		t.Fatal(err)
	}
	banFound(t, sum.adapters)
}
