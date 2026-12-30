package domain

import (
	"math"
	"testing"
	"time"
)

// Old TestRetryBackoff: the waits double from 500ms to at most 32s, with up
// to a quarter more.
func TestRetryBackoff(t *testing.T) {
	for attempt, base := range map[int]time.Duration{1: 500 * time.Millisecond, 2: time.Second, 6: 16 * time.Second,
		7: 32 * time.Second, 10: 32 * time.Second, 64: 32 * time.Second,
		// No count, however absurd, gives a shorter or a longer wait.
		0: 500 * time.Millisecond, -5: 500 * time.Millisecond, math.MaxInt: 32 * time.Second, math.MinInt: 500 * time.Millisecond} {
		for range 50 {
			if d := DefaultRetryPolicy().Delay(attempt); d < base || d > base+base/4 {
				t.Fatalf("Backoff(%d) = %v, want %v..%v", attempt, d, base, base+base/4)
			}
		}
	}
}

// A channel gets ten retries; a suspect one under silent probing gets one
// quick retry, and a cold channel with a healthy alternative gets two quick
// retries, all capped by MaxRetries. Probing wins over cold.
func TestRetryBudget(t *testing.T) {
	for _, c := range []struct {
		maxRetries int
		probing    bool
		cold       bool
		want       int
	}{
		{MaxRetries, false, false, MaxRetries},
		{MaxRetries, false, true, FastRetries},
		{5, false, true, FastRetries},
		{1, false, true, 1},
		{0, false, true, 0},
		{MaxRetries, true, false, SuspectRetries},
		{MaxRetries, true, true, SuspectRetries},
		{5, true, false, SuspectRetries},
		{0, true, false, 0},
	} {
		p := DefaultRetryPolicy()
		p.MaxRetries = c.maxRetries
		if got := p.Budget(c.probing, c.cold); got != c.want {
			t.Fatalf("Budget(max=%d, probing=%v, cold=%v) = %d, want %d", c.maxRetries, c.probing, c.cold, got, c.want)
		}
	}
}

// RouteCursor.Enter computes silent-probe and cold-start eligibility once and
// derives Budget from them: a suspect candidate probes only while a healthy
// unspent alternative remains and the user did not explicitly choose it; a
// cold candidate gets FastRetries only when not probing, not chosen, not in
// manual mode, and a healthy unspent alternative remains.
func TestRouteCursorEnterProbingAndBudget(t *testing.T) {
	now := time.Unix(1000, 0)
	cands := []Candidate{
		{Channel: "a", Upstream: "u1"},
		{Channel: "b", Upstream: "u2"},
	}
	for _, tc := range []struct {
		name        string
		cands       []Candidate
		failures    map[string]time.Time
		spent       map[string]bool
		chosen      bool
		manual      bool
		cold        bool
		wantProbing bool
		wantCold    bool
		wantBudget  int
	}{
		{"warm healthy candidate", cands, map[string]time.Time{}, map[string]bool{}, false, false, false, false, false, MaxRetries},
		{"cold with healthy alternative", cands, map[string]time.Time{}, map[string]bool{}, false, false, true, false, true, FastRetries},
		{"cold in manual mode gets full budget", cands, map[string]time.Time{}, map[string]bool{}, false, true, true, false, false, MaxRetries},
		{"cold explicitly chosen gets full budget", cands, map[string]time.Time{}, map[string]bool{}, true, false, true, false, false, MaxRetries},
		{"cold on last remaining channel gets full budget", cands[:1], map[string]time.Time{}, map[string]bool{}, false, false, true, false, false, MaxRetries},
		{"cold with all alternatives spent gets full budget", cands, map[string]time.Time{}, map[string]bool{"b|u2": true}, false, false, true, false, false, MaxRetries},
		{"cold with only suspect alternative gets full budget", cands, map[string]time.Time{"b|u2": now.Add(-time.Minute)}, map[string]bool{}, false, false, true, false, false, MaxRetries},
		{"suspect beats cold when healthy alternative remains", cands, map[string]time.Time{"a|u1": now.Add(-time.Minute)}, map[string]bool{}, false, false, true, true, false, SuspectRetries},
		{"suspect with healthy alternative", cands, map[string]time.Time{"a|u1": now.Add(-time.Minute)}, map[string]bool{}, false, false, false, true, false, SuspectRetries},
		{"suspect with all alternatives suspect", cands, map[string]time.Time{"a|u1": now.Add(-time.Minute), "b|u2": now.Add(-time.Minute)}, map[string]bool{}, false, false, false, false, false, MaxRetries},
		{"suspect with all alternatives spent", cands, map[string]time.Time{"a|u1": now.Add(-time.Minute)}, map[string]bool{"b|u2": true}, false, false, false, false, false, MaxRetries},
		{"suspect explicitly chosen", cands, map[string]time.Time{"a|u1": now.Add(-time.Minute)}, map[string]bool{}, true, false, false, false, false, MaxRetries},
		{"expired suspect mark warm", cands, map[string]time.Time{"a|u1": now.Add(-SuspectWindow - time.Second)}, map[string]bool{}, false, false, false, false, false, MaxRetries},
		{"expired suspect mark cold", cands, map[string]time.Time{"a|u1": now.Add(-SuspectWindow - time.Second)}, map[string]bool{}, false, false, true, false, true, FastRetries},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := RouteCursor{
				Candidates: tc.cands,
				Failures:   testHealthMap(tc.failures),
				Spent:      tc.spent,
				Chosen:     tc.chosen,
				Manual:     tc.manual,
				Policy:     DefaultRetryPolicy(),
			}
			cur.Enter(now, tc.cold)
			if cur.Probing != tc.wantProbing || cur.Cold != tc.wantCold || cur.Budget != tc.wantBudget {
				t.Fatalf("Probing=%v Cold=%v Budget=%d, want %v/%v/%d",
					cur.Probing, cur.Cold, cur.Budget, tc.wantProbing, tc.wantCold, tc.wantBudget)
			}
			d := cur.Judge(Failure{Class: FailUnavailable}, 1, now)
			wantQuiet := tc.wantProbing || tc.wantCold
			if d.Verdict != Retry || d.Quiet != wantQuiet {
				t.Fatalf("Judge(503) = %+v, want Retry Quiet=%v", d, wantQuiet)
			}
		})
	}

	// Served clears Cold and restores full budget.
	cur := RouteCursor{Candidates: cands, Failures: HealthMap{}, Spent: map[string]bool{}, Policy: DefaultRetryPolicy()}
	cur.Enter(now, true)
	if !cur.Cold || cur.Budget != FastRetries {
		t.Fatalf("before Served: Cold=%v Budget=%d", cur.Cold, cur.Budget)
	}
	cur.Served()
	if cur.Cold || cur.Probing || cur.Budget != MaxRetries {
		t.Fatalf("after Served: Cold=%v Probing=%v Budget=%d", cur.Cold, cur.Probing, cur.Budget)
	}
}

func TestRouteCursorJudgeNonSwitchableBypassesFastFail(t *testing.T) {
	now := time.Unix(2000, 0)
	cands := []Candidate{
		{Channel: "a", Upstream: "u1"},
		{Channel: "b", Upstream: "u2"},
	}
	for _, tc := range []struct {
		name       string
		failures   map[string]time.Time
		f          Failure
		next       int
		wantBudget int
		wantQuiet  bool
	}{
		{"cold infra gets full visible budget", map[string]time.Time{}, Failure{Class: FailUnavailable, Infra: true}, 1, MaxRetries, false},
		{"probing infra gets full visible budget", map[string]time.Time{"a|u1": now.Add(-time.Minute)}, Failure{Class: FailUnavailable, Infra: true}, 1, MaxRetries, false},
		{"cold path with no alternative gets full visible budget", map[string]time.Time{}, Failure{Class: FailUnavailable, Path: ReasonMachineUnavailable}, -1, MaxRetries, false},
		{"probing path with no alternative gets full visible budget", map[string]time.Time{"a|u1": now.Add(-time.Minute)}, Failure{Class: FailUnavailable, Path: ReasonMachineUnavailable}, -1, MaxRetries, false},
		{"cold path with alternative off path keeps cold fast-fail", map[string]time.Time{}, Failure{Class: FailUnavailable, Path: ReasonMachineUnavailable}, 1, FastRetries, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cur := RouteCursor{
				Candidates: cands,
				Failures:   testHealthMap(tc.failures),
				Spent:      map[string]bool{},
				Policy:     DefaultRetryPolicy(),
			}
			cur.Enter(now, true)
			d := cur.Judge(tc.f, tc.next, now)
			if d.Verdict != Retry || d.Budget != tc.wantBudget || d.Quiet != tc.wantQuiet {
				t.Fatalf("Judge = %+v, want Retry Budget=%d Quiet=%v", d, tc.wantBudget, tc.wantQuiet)
			}
		})
	}
}

func testHealthMap(m map[string]time.Time) HealthMap {
	out := HealthMap{}
	for k, at := range m {
		out[HealthEntry{Key: k}] = at
	}
	return out
}

func TestSkipRemembersChannelFaultUntilRecovery(t *testing.T) {
	now := time.Unix(1000, 0)
	cur := RouteCursor{Candidates: []Candidate{{Channel: "a"}, {Channel: "b"}},
		Failures: HealthMap{}, Spent: map[string]bool{}, Policy: DefaultRetryPolicy()}
	cur.Enter(now, false)
	fault := Failure{Class: FailUnavailable}
	skip := Failure{Class: FailInterrupted, Skipped: true}
	for _, f := range []Failure{fault, {Infra: true}, {Path: ReasonMachineUnavailable}} {
		if d := cur.Judge(f, 1, now); d.Verdict != Retry || d.Blame {
			t.Fatalf("before skip: %+v", d)
		}
	}
	if d := cur.Judge(skip, 1, now); !d.Blame || d.Verdict != Switch {
		t.Fatalf("lost the earlier channel error: %+v", d)
	}
	cur.At = 1
	cur.Enter(now, false)
	if d := cur.Judge(skip, -1, now); d.Blame || d.Stop != StopAllChannels {
		t.Fatalf("transferred the previous channel's error: %+v", d)
	}
	cur.Enter(now, false)
	cur.Judge(fault, 0, now)
	cur.Served()
	if d := cur.Judge(skip, 0, now); d.Blame {
		t.Fatalf("revived a recovered fault: %+v", d)
	}
}
