// Package worktest is the contract suite of work/app.Items. A fake and a
// real implementation run one contract: the store runs it on both
// engines, the app layer's in-memory fake runs it from an external test
// package, and Degraded wraps an exact implementation in the worst index
// the Candidates contract allows. The store's own effects (hooks, Hints,
// the lease table, commit faults) are tested next to the store.
package worktest

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/app"
	"github.com/mochyai/mochy/internal/work/domain"
)

// Subject is one app.Items under the suite, with the fixture operations
// the port has no call for. The commands run through an app.Queue on
// Items, in a Tx of InTx, as every caller runs them.
type Subject interface {
	Items() app.Items
	// InTx runs fn in one Tx of the Items' database; a fake with none
	// runs fn once with a nil Tx.
	InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error) error
	// Acquire claims id at the Env clock's now as this process when who
	// is "", else as the live process named who, which Kill ends. It
	// Holds the FenceKey as a claim does, so concurrent calls contend as
	// concurrent claimers do.
	Acquire(t *testing.T, id domain.ItemID, spec domain.KindSpec, who string) (app.AttemptInput, error)
	// Kill ends who's liveness, as a crash does.
	Kill(t *testing.T, who string)
	// Self is this process's identity, the holder Orphans answers for.
	Self() domain.HolderID
	// Wakes subscribes to what makes up for an inexact Candidates answer:
	// ready Hints and Resyncs. It is nil for an implementation whose
	// every answer is one snapshot of the source of truth.
	Wakes(ctx context.Context) <-chan store.Hint
}

// Env is what Run gives a Subject's constructor: the clock the suite
// advances and the spec lookup to enqueue with, which a case may change
// after enqueue.
type Env struct {
	Clock *logicalclock.Clock
	Kinds func(domain.KindName) (domain.KindSpec, error)
}

// Run runs every case on a fresh Subject. The cases may share one
// database, so a case reads only its own items or its own kinds.
func Run(t *testing.T, newSubject func(*testing.T, Env) Subject) {
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			specs := newSpecs()
			env := Env{Clock: logicalclock.New(time.Now().UTC().Truncate(time.Microsecond)), Kinds: specs.lookup}
			s := newSubject(t, env)
			c.fn(&fixture{T: t, s: s, items: s.Items(), queue: app.NewQueue(s.Items(), env.Clock),
				clock: env.Clock, specs: specs, wakes: s.Wakes(t.Context())})
		})
	}
}

type testCase struct {
	name string
	fn   func(*fixture)
}

var cases = concat(claimCases, commandCases, keyCases, candidateCases)

func concat(lists ...[]testCase) []testCase {
	var out []testCase
	for _, l := range lists {
		out = append(out, l...)
	}
	return out
}

// baseSpecs are the kinds every case may enqueue.
var baseSpecs = map[domain.KindName]domain.KindSpec{
	"job":  {MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}, Timeout: time.Minute, Retention: time.Hour},
	"once": {MaxAttempts: 1, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}, Timeout: time.Minute, Retention: time.Hour},
	"branch": {MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}, Timeout: time.Minute, Retention: time.Hour,
		FenceKey: func(_ domain.ItemID, p []byte) string { return "branch:" + string(p) }},
	// keyed is the old task shape: no overall timeout, kept forever, and
	// its key stays taken after the item ends.
	"keyed": {MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: 10 * time.Second}, KeepKey: true},
}

// specs is one case's spec table.
type specs struct {
	mu sync.Mutex
	m  map[domain.KindName]domain.KindSpec
}

func newSpecs() *specs {
	s := &specs{m: map[domain.KindName]domain.KindSpec{}}
	for k, v := range baseSpecs {
		s.m[k] = v
	}
	return s
}

func (s *specs) lookup(k domain.KindName) (domain.KindSpec, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	spec, ok := s.m[k]
	if !ok {
		return domain.KindSpec{}, domain.ErrUnknownKind
	}
	return spec, nil
}

func (s *specs) set(k domain.KindName, spec domain.KindSpec) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[k] = spec
}

// seq makes kinds and dedupe keys unique within the test binary.
var seq atomic.Int64

// kind registers a kind of its own with base's spec, so the case's
// Candidates and Purge see no other case's items.
func (f *fixture) kind(base domain.KindName) domain.KindName {
	f.Helper()
	spec, err := f.specs.lookup(base)
	if err != nil {
		f.Fatal(err)
	}
	k := domain.KindName(fmt.Sprintf("%s-%d", base, seq.Add(1)))
	f.specs.set(k, spec)
	return k
}

func key(prefix string) domain.DedupeKey {
	return domain.DedupeKey(fmt.Sprintf("%s-%d", prefix, seq.Add(1)))
}

// fixture is one case's view of its Subject.
type fixture struct {
	*testing.T
	s     Subject
	items app.Items
	queue *app.Queue
	clock *logicalclock.Clock
	specs *specs
	wakes <-chan store.Hint
}

func (f *fixture) spec(k domain.KindName) domain.KindSpec {
	f.Helper()
	spec, err := f.specs.lookup(k)
	if err != nil {
		f.Fatal(err)
	}
	return spec
}

func (f *fixture) enqueue(kind domain.KindName, payload string) domain.ItemID {
	f.Helper()
	return f.enqueueAt(kind, "", payload, f.clock.Now())
}

func (f *fixture) enqueueAt(kind domain.KindName, k domain.DedupeKey, payload string, due time.Time) domain.ItemID {
	f.Helper()
	req := app.EnqueueReq{Kind: kind, Key: k, Payload: []byte(payload), Due: due}
	id, created, err := f.submitReq(req)
	if err != nil || !created {
		f.Fatalf("Enqueue %s: created %v, err %v", kind, created, err)
	}
	return id
}

// submitReq enqueues req in a Tx of its own.
func (f *fixture) submitReq(req app.EnqueueReq) (id domain.ItemID, created bool, err error) {
	err = f.s.InTx(f.Context(), func(ctx context.Context, tx store.Tx) error {
		id, created, err = f.queue.EnqueueTx(ctx, tx, req)
		return err
	})
	return id, created, err
}

func (f *fixture) wake(ref app.ItemRef, at time.Time) error {
	return f.s.InTx(f.Context(), func(ctx context.Context, tx store.Tx) error { return f.queue.WakeTx(ctx, tx, ref, at) })
}

func (f *fixture) reschedule(ref app.ItemRef, at time.Time) error {
	return f.s.InTx(f.Context(), func(ctx context.Context, tx store.Tx) error {
		return f.queue.RescheduleTx(ctx, tx, ref, at)
	})
}

func (f *fixture) void(ref app.ItemRef) error {
	return f.s.InTx(f.Context(), func(ctx context.Context, tx store.Tx) error { return f.queue.VoidTx(ctx, tx, ref) })
}

func (f *fixture) get(id domain.ItemID) (domain.Item, []domain.AttemptRecord) {
	f.Helper()
	it, recs, err := f.items.Get(f.Context(), app.RefID(id))
	if err != nil {
		f.Fatalf("Get %s: %v", id, err)
	}
	return it, recs
}

func (f *fixture) state(id domain.ItemID) domain.ItemState {
	f.Helper()
	it, _ := f.get(id)
	return it.State()
}

// try claims id as who ("" for this process) with its kind's current spec.
func (f *fixture) try(id domain.ItemID, who string) (app.AttemptInput, error) {
	f.Helper()
	it, _ := f.get(id)
	return f.s.Acquire(f.T, id, f.spec(it.Kind()), who)
}

func (f *fixture) acquire(id domain.ItemID, who string) app.AttemptInput {
	f.Helper()
	in, err := f.try(id, who)
	if err != nil {
		f.Fatalf("Acquire %s for %q: %v", id, who, err)
	}
	return in
}

func (f *fixture) kill(who string) { f.Helper(); f.s.Kill(f.T, who) }

// end ends in's attempt with out at now under its kind's current spec.
func (f *fixture) end(in app.AttemptInput, out domain.Outcome) (domain.ItemState, error) {
	f.Helper()
	return f.items.End(f.Context(), in.No, in.Lease, out, f.clock.Now(), f.spec(in.Kind))
}

func succeeded() domain.Outcome { return domain.Outcome{Kind: domain.OutcomeSucceeded} }

func has(vs []domain.ClaimableView, id domain.ItemID) bool {
	for _, v := range vs {
		if v.ID == id {
			return true
		}
	}
	return false
}
