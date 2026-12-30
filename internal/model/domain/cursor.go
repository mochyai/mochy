package domain

import (
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// HealthEntry identifies one scoped channel health record.
type HealthEntry struct {
	Scope Scope
	Key   string
}

// HealthMark is one observed health failure to clear once the candidate serves.
type HealthMark struct {
	Scope Scope
	At    time.Time
}

// HealthMap holds active channel failure timestamps keyed by (Scope, HealthKey).
type HealthMap map[HealthEntry]time.Time

// Set records at under (scope, key), allocating the map when nil.
func (m *HealthMap) Set(scope Scope, key string, at time.Time) {
	if *m == nil {
		*m = HealthMap{}
	}
	(*m)[HealthEntry{Scope: scope, Key: key}] = at
}

// RouteCursor tracks one chain. A public route and its source route each own
// their position and budget. Health is shared by (scope, binding key).
type RouteCursor struct {
	Candidates     []Candidate
	Owner          kernel.OwnerID
	Manual, Chosen bool
	Failures       HealthMap
	At, Calls      int
	Spent          map[string]bool
	Policy         RetryPolicy
	observed       []HealthMark
	Budget         int
	// HadFailure is local to this candidate, independent of retry count
	// (which includes path and storage errors) and earlier health marks.
	// It records whether any attempt on this candidate faulted channel health.
	HadFailure bool
	blame      Scope
	// Probing reports that the current candidate is under fixed silent
	// suspect probing (marked within SuspectWindow, a healthy unspent
	// alternative remains, and not explicitly chosen by the user).
	Probing bool
	// Cold reports that the current candidate has no active prompt-cache
	// warmth, is not suspect-probing, has a healthy unspent alternative,
	// and is neither explicitly chosen nor in manual mode; it gets
	// FastRetries silent retries before failing over.
	Cold bool
}

// BlameScope returns the health Scope faulted on the current candidate.
func (c *RouteCursor) BlameScope() Scope { return c.blame }

// RecordFault records a health fault scope on the current candidate.
func (c *RouteCursor) RecordFault(s Scope) {
	c.HadFailure = true
	c.blame = s
}

// MergeFault carries an unrecovered source fault from an inner aggregate
// cursor onto its outer public cursor across source switches and passes.
func (c *RouteCursor) MergeFault(inner *RouteCursor) {
	if inner.HadFailure {
		c.RecordFault(inner.blame)
	}
}

func (c *RouteCursor) healthScopes(cd Candidate) (Scope, Scope, bool) {
	if cd.Scope.IsSystem() && c.Owner != "" {
		return cd.Scope, OwnerScope(c.Owner), true
	}
	return cd.Scope, Scope{}, false
}

// Enter freezes the retry budget, silent-probe / cold-start mode and the
// scoped failure marks this candidate can clear.
func (c *RouteCursor) Enter(now time.Time, cold bool) {
	markedAt := func(sc Scope, key string) (time.Time, bool) {
		at, ok := c.Failures[HealthEntry{Scope: sc, Key: key}]
		return at, ok
	}
	suspect := func(cd Candidate) bool {
		key := cd.HealthKey()
		s1, s2, two := c.healthScopes(cd)
		if at, ok := markedAt(s1, key); ok && now.Sub(at) < c.Policy.SuspectWindow {
			return true
		}
		if two {
			if at, ok := markedAt(s2, key); ok && now.Sub(at) < c.Policy.SuspectWindow {
				return true
			}
		}
		return false
	}
	healthy := false
	for i, cd := range c.Candidates {
		healthy = healthy || i != c.At && !c.Spent[cd.HealthKey()] && !suspect(cd)
	}
	cd := c.Candidates[c.At]
	c.observed = nil
	key := cd.HealthKey()
	s1, s2, two := c.healthScopes(cd)
	if at, ok := markedAt(s1, key); ok {
		c.observed = append(c.observed, HealthMark{Scope: s1, At: at})
	}
	if two {
		if at, ok := markedAt(s2, key); ok {
			c.observed = append(c.observed, HealthMark{Scope: s2, At: at})
		}
	}
	c.Probing = suspect(cd) && healthy && !c.Chosen
	c.Cold = cold && !c.Probing && healthy && !c.Chosen && !c.Manual
	c.Budget = c.Policy.Budget(c.Probing, c.Cold)
	c.Calls = 0
	c.HadFailure = false
	c.blame = Scope{}
}

// Judge advances the retry count and records a failure only when the
// candidate is spent and the failure belongs to it. Non-switchable failures
// (deployment storage errors, or path failures with no candidate off that
// path) bypass channel fast-fail caps and silence.
func (c *RouteCursor) Judge(f Failure, next int, now time.Time) Decision {
	c.Calls++
	budget, quiet := c.Budget, c.Probing || c.Cold
	if f.Infra || (f.Path != "" && next < 0) || ((f.HardTimeout || f.SendTimeout) && (f.ExecutorLost || f.InGrace)) {
		budget, quiet = c.Policy.MaxRetries, false
	}
	cd := c.Candidates[c.At]
	d := Decide(f, Chain{
		Calls: c.Calls, Budget: budget, Manual: c.Manual,
		HadFailure: c.HadFailure, PriorBlame: c.blame,
		Scope: cd.Scope, Owner: c.Owner,
		Next: next >= 0, Quiet: quiet,
	})
	if fault, scope := f.HealthBlame(cd.Scope, c.Owner); fault {
		c.RecordFault(scope)
	}
	if d.Verdict == Switch || d.Verdict == Stop {
		key := cd.HealthKey()
		c.Spent[key] = true
		if d.Blame {
			c.Failures.Set(d.BlameScope, key, now)
		}
	}
	return d
}

// Served returns the observed scoped failure cutoffs and whether the saved spent list changed.
func (c *RouteCursor) Served() ([]HealthMark, bool) {
	marks, changed := c.observed, len(c.Spent) > 0
	key := c.Candidates[c.At].HealthKey()
	for _, m := range marks {
		delete(c.Failures, HealthEntry{Scope: m.Scope, Key: key})
	}
	clear(c.Spent)
	c.HadFailure = false
	c.blame = Scope{}
	c.observed, c.Calls, c.Budget, c.Probing, c.Cold = nil, 0, c.Policy.MaxRetries, false, false
	return marks, changed
}
