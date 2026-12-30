package domain

import (
	"errors"
	"reflect"
	"testing"
)

func TestRestoreRoundTrip(t *testing.T) {
	r := begun(t)
	if _, _, err := r.Interrupt(validAttr().AttemptID, t0); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.Finish(Finish{OutcomeCompleted, TokenUsage{Known: true, Output: 4, Searches: 2}}, t0); err != nil {
		t.Fatal(err)
	}
	got, err := Restore(r.Snapshot())
	if err != nil || !reflect.DeepEqual(got.Snapshot(), r.Snapshot()) {
		t.Fatalf("Restore = %+v, %v", got, err)
	}
}

func TestRestoreRejects(t *testing.T) {
	base := begun(t).Snapshot()
	tests := []struct {
		name string
		edit func(*Snapshot)
		err  error
	}{
		{"no id", func(s *Snapshot) { s.ID = "" }, ErrInvalidAttribution},
		{"bad attribution", func(s *Snapshot) { s.Attribution.Owner = "" }, ErrInvalidAttribution},
		{"unknown status", func(s *Snapshot) { s.Status = "gone" }, ErrInvalidUsage},
		{"open with usage", func(s *Snapshot) { s.Usage = TokenUsage{Known: true} }, ErrInvalidUsage},
		{"interrupted late", func(s *Snapshot) { s.Status, s.Late = StatusInterrupted, true }, ErrInvalidUsage},
		{"negative usage", func(s *Snapshot) {
			s.Status, s.Usage = StatusCompleted, TokenUsage{Known: true, Input: -1}
		}, ErrInvalidUsage},
	}
	for _, tt := range tests {
		s := base
		tt.edit(&s)
		if _, err := Restore(s); !errors.Is(err, tt.err) {
			t.Errorf("%s: Restore = %v, want %v", tt.name, err, tt.err)
		}
	}
}

func TestSnapshotCostMicro(t *testing.T) {
	priced := validAttr()
	priced.Price = Price{Input: 2 * MicroCredits, Cached: MicroCredits / 2, CacheWrite: 3 * MicroCredits, Output: 5 * MicroCredits}

	r, _, err := Begin("cost-open", priced, t0)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Snapshot().CostMicro; got != 0 {
		t.Fatalf("open record CostMicro = %d, want 0", got)
	}

	// Unknown usage on a priced record charges nothing.
	rUnknown, _, err := Begin("cost-unknown", priced, t0)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rUnknown.Finish(Finish{OutcomeFailed, TokenUsage{}}, t0); err != nil {
		t.Fatal(err)
	}
	if got := rUnknown.Snapshot().CostMicro; got != 0 {
		t.Fatalf("unknown usage CostMicro = %d, want 0", got)
	}

	// Known usage on a priced record populates CostMicro via Price.Cost.
	usage := TokenUsage{Known: true, Input: 100, CachedInput: 20, CacheWrite: 10, Output: 7}
	if _, _, err := r.Finish(Finish{OutcomeCompleted, usage}, t0); err != nil {
		t.Fatal(err)
	}
	want := priced.Price.Cost(usage)
	if got := r.Snapshot().CostMicro; got != want || want == 0 {
		t.Fatalf("finished CostMicro = %d, want %d", got, want)
	}

	// Restore computes CostMicro from Attribution.Price and Usage even when
	// the input Snapshot leaves CostMicro zero.
	raw := r.Snapshot()
	raw.CostMicro = 0
	restored, err := Restore(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got := restored.Snapshot().CostMicro; got != want {
		t.Fatalf("restored CostMicro = %d, want %d", got, want)
	}

	// Zero price yields zero CostMicro even with known usage.
	rFree := begun(t)
	if _, _, err := rFree.Finish(Finish{OutcomeCompleted, usage}, t0); err != nil {
		t.Fatal(err)
	}
	if got := rFree.Snapshot().CostMicro; got != 0 {
		t.Fatalf("unpriced CostMicro = %d, want 0", got)
	}
}
