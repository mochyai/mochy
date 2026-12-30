package domain

import (
	"errors"
	"math"
	"reflect"
	"testing"
	"time"
)

var t0 = time.Date(2026, 10, 30, 12, 34, 0, 0, time.UTC)

func begun(t *testing.T) *UsageRecord {
	t.Helper()
	r, ch, err := Begin("req1", validAttr(), t0)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Event != UsageBegun || ch.Transition.From.Status != "" || ch.Transition.To.Status != StatusOpen {
		t.Fatalf("Begin change = %+v", ch)
	}
	return r
}

func TestBeginRejects(t *testing.T) {
	if _, _, err := Begin("", validAttr(), t0); !errors.Is(err, ErrInvalidAttribution) {
		t.Errorf("empty id: %v", err)
	}
	a := validAttr()
	a.ChannelID = ""
	if _, _, err := Begin("req1", a, t0); !errors.Is(err, ErrInvalidAttribution) {
		t.Errorf("bad attribution: %v", err)
	}
}

func TestMatchBegin(t *testing.T) {
	r := begun(t)
	if err := r.MatchBegin(validAttr()); err != nil {
		t.Errorf("same attribution: %v", err)
	}
	a := validAttr()
	a.ChannelID = "c2"
	if err := r.MatchBegin(a); !errors.Is(err, ErrBeginConflict) {
		t.Errorf("other channel: %v", err)
	}

	// Price tiers and search rate are part of frozen attribution.
	tp := validAttr()
	tp.Price = Price{
		Input:  micro(1),
		Search: micro(0.01),
		Tiers:  []PriceTier{{AboveTokens: 100_000, Input: micro(2), Output: micro(6)}},
	}
	rTier, chTier, err := Begin("req-tier", tp, t0)
	if err != nil {
		t.Fatal(err)
	}
	// Mutating Tiers returned on Begin's Change must not mutate the frozen record.
	chTier.Transition.Attribution.Price.Tiers[0].Input = micro(99)
	if err := rTier.MatchBegin(tp); err != nil {
		t.Errorf("same tiered price after mutating Change tiers: %v", err)
	}
	diffTier := tp
	diffTier.Price.Tiers = []PriceTier{{AboveTokens: 200_000, Input: micro(2), Output: micro(6)}}
	if err := rTier.MatchBegin(diffTier); !errors.Is(err, ErrBeginConflict) {
		t.Errorf("different tier threshold: %v", err)
	}
	diffSearch := tp
	diffSearch.Price.Search = micro(0.02)
	if err := rTier.MatchBegin(diffSearch); !errors.Is(err, ErrBeginConflict) {
		t.Errorf("different search price: %v", err)
	}
}

func TestFinishTransitions(t *testing.T) {
	done := Finish{OutcomeCompleted, TokenUsage{Known: true, Input: 5, Output: 2}}
	tests := []struct {
		name      string
		interrupt bool
		first     *Finish
		f         Finish
		wantEv    EventKind
		changed   bool
		err       error
		late      bool
	}{
		{"open to completed", false, nil, done, UsageFinished, true, nil, false},
		{"open to failed unknown", false, nil, Finish{OutcomeFailed, TokenUsage{}}, UsageFinished, true, nil, false},
		{"interrupted upgraded", true, nil, done, UsageUpgraded, true, nil, true},
		{"same finish replayed", false, &done, done, "", false, nil, false},
		{"other finish conflicts", false, &done, Finish{OutcomeFailed, TokenUsage{}}, "", false, ErrFinishConflict, false},
		{"bad outcome", false, nil, Finish{"lost", TokenUsage{}}, "", false, ErrInvalidUsage, false},
		{"bad usage", false, nil, Finish{OutcomeCompleted, TokenUsage{Output: 3}}, "", false, ErrInvalidUsage, false},
	}
	for _, tt := range tests {
		r := begun(t)
		if tt.interrupt {
			if _, _, err := r.Interrupt(validAttr().AttemptID, t0); err != nil {
				t.Fatal(err)
			}
		}
		if tt.first != nil {
			if _, _, err := r.Finish(*tt.first, t0); err != nil {
				t.Fatal(err)
			}
		}
		before := r.Snapshot()
		ch, changed, err := r.Finish(tt.f, t0.Add(time.Minute))
		if !errors.Is(err, tt.err) || changed != tt.changed || ch.Event != tt.wantEv {
			t.Errorf("%s: Finish = %v, %v, %v", tt.name, ch.Event, changed, err)
			continue
		}
		s := r.Snapshot()
		if !changed {
			if !reflect.DeepEqual(s, before) {
				t.Errorf("%s: unchanged Finish mutated record", tt.name)
			}
			continue
		}
		if s.Status != Status(tt.f.Outcome) || s.Usage != tt.f.Usage || s.Late != tt.late {
			t.Errorf("%s: snapshot = %+v", tt.name, s)
		}
		if ch.Transition.To != (State{s.Status, s.Usage}) {
			t.Errorf("%s: transition to = %+v", tt.name, ch.Transition.To)
		}
	}
}

func TestInterrupt(t *testing.T) {
	r := begun(t)
	if _, _, err := r.Interrupt("exec:e1#2", t0); !errors.Is(err, ErrAttemptMismatch) {
		t.Errorf("other attempt: %v", err)
	}
	ch, changed, err := r.Interrupt(validAttr().AttemptID, t0)
	if err != nil || !changed || ch.Event != UsageInterrupted || r.Status() != StatusInterrupted {
		t.Fatalf("Interrupt = %+v, %v, %v", ch, changed, err)
	}
	if _, changed, err := r.Interrupt(validAttr().AttemptID, t0); changed || err != nil {
		t.Errorf("repeat Interrupt = %v, %v", changed, err)
	}
	if _, _, err := r.Finish(Finish{OutcomeCompleted, TokenUsage{}}, t0); err != nil {
		t.Fatal(err)
	}
	if _, changed, err := r.Interrupt(validAttr().AttemptID, t0); changed || err != nil {
		t.Errorf("Interrupt on terminal = %v, %v", changed, err)
	}
	if r.Status() != StatusCompleted {
		t.Errorf("status = %s", r.Status())
	}
}

// A live Finish takes counts up to MaxTokens and refuses anything above,
// whichever field carries it: a hostile or broken upstream's number is not
// usage and must not reach the charge. A refused Finish changes nothing, so
// the record can still be interrupted or finished with a sane report.
// Restore keeps loading a stored count of any size, or one bad row would
// fail every read of its request, the attempt-end transaction included.
func TestFinishBoundsEachCount(t *testing.T) {
	field := map[string]func(*TokenUsage, int64){
		"input":       func(u *TokenUsage, v int64) { u.Input = v },
		"cached":      func(u *TokenUsage, v int64) { u.CachedInput = v },
		"cache write": func(u *TokenUsage, v int64) { u.CacheWrite = v },
		"output":      func(u *TokenUsage, v int64) { u.Output = v },
		"reasoning":   func(u *TokenUsage, v int64) { u.Reasoning = v },
	}
	for name, set := range field {
		at := TokenUsage{Known: true}
		set(&at, MaxTokens)
		if _, _, err := begun(t).Finish(Finish{OutcomeCompleted, at}, t0); err != nil {
			t.Errorf("%s at MaxTokens: %v", name, err)
		}
		for _, v := range []int64{MaxTokens + 1, math.MaxInt64} {
			over := TokenUsage{Known: true}
			set(&over, v)
			r := begun(t)
			if _, changed, err := r.Finish(Finish{OutcomeCompleted, over}, t0); !errors.Is(err, ErrInvalidUsage) || changed {
				t.Errorf("%s = %d: changed %v, err %v", name, v, changed, err)
			}
			if r.Status() != StatusOpen || r.Snapshot().Usage != (TokenUsage{}) {
				t.Errorf("%s = %d: refused Finish changed the record: %+v", name, v, r.Snapshot())
			}
			if _, changed, err := r.Interrupt(validAttr().AttemptID, t0); err != nil || !changed {
				t.Errorf("%s = %d: record not interruptable after the refusal: %v %v", name, v, changed, err)
			}
			snap := Snapshot{ID: "req1", Attribution: validAttr(), StartedAt: t0, Status: StatusCompleted, Usage: over, EndedAt: t0}
			if _, err := Restore(snap); err != nil {
				t.Errorf("%s = %d: stored record no longer loads: %v", name, v, err)
			}
		}
	}

	// Search count has its own bound MaxSearches; live Finish refuses above it while Restore still loads.
	if _, _, err := begun(t).Finish(Finish{OutcomeCompleted, TokenUsage{Known: true, Searches: MaxSearches}}, t0); err != nil {
		t.Errorf("searches at MaxSearches: %v", err)
	}
	for _, v := range []int64{-1, MaxSearches + 1, math.MaxInt64} {
		over := TokenUsage{Known: true, Searches: v}
		r := begun(t)
		if _, changed, err := r.Finish(Finish{OutcomeCompleted, over}, t0); !errors.Is(err, ErrInvalidUsage) || changed {
			t.Errorf("searches = %d: changed %v, err %v", v, changed, err)
		}
	}
}
