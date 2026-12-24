package data_test

import (
	"context"
	"fmt"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	storetest.CheckMigrationParity(t, []store.Migrations{workdata.Migrations()})
}

var specs = map[domain.KindName]domain.KindSpec{
	"job": {MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}, Timeout: time.Minute, Retention: time.Hour},
	// owned has its own attempt end; MaxAttempts 2 lets one failure retry.
	"owned": {MaxAttempts: 2, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}, Timeout: time.Minute, Retention: time.Hour},
	"once":  {MaxAttempts: 1, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}, Timeout: time.Minute, Retention: time.Hour},
	"branch": {MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute}, Timeout: time.Minute, Retention: time.Hour,
		FenceKey: func(_ domain.ItemID, p []byte) string { return "branch:" + string(p) }},
	// keyed is the old task shape: no overall timeout, kept forever, and
	// its key stays taken after the item ends.
	"keyed": {MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: 10 * time.Second}, KeepKey: true},
}

func lookup(k domain.KindName) (domain.KindSpec, error) {
	s, ok := specs[k]
	if !ok {
		return domain.KindSpec{}, domain.ErrUnknownKind
	}
	return s, nil
}

// terminal is one Terminal hook call; check is Leases.Check of its lease
// inside the hook's Tx.
type terminal struct {
	ev    domain.ItemTerminated
	lease kernel.LeaseRef
	check error
}

type fx struct {
	st    *workdata.Store
	db    store.DB
	clock *logicalclock.Clock
	opts  workdata.Options

	mu     sync.Mutex
	ghosts map[string]string // who -> holder of a process acquire handed to
	ended  []domain.AttemptEnded
	// hookLeases are the leases the AttemptEnd hooks got, in ended's
	// order, with Leases.Check of each in its Tx.
	hookLeases []terminal
	own        []domain.AttemptEnded
	terms      []terminal
}

func newFx(db store.DB) *fx {
	f := &fx{db: db, clock: logicalclock.New(time.Now().UTC().Truncate(time.Microsecond)), ghosts: map[string]string{}}
	f.opts = workdata.Options{
		Kinds: lookup,
		Hooks: []app.AttemptEndHook{func(_ context.Context, tx store.Tx, ev domain.AttemptEnded, lease kernel.LeaseRef) error {
			check := f.db.Leases().Check(tx, lease)
			f.mu.Lock()
			defer f.mu.Unlock()
			f.ended = append(f.ended, ev)
			f.hookLeases = append(f.hookLeases, terminal{lease: lease, check: check})
			return nil
		}},
		Own: map[domain.KindName]app.AttemptEndHook{"owned": func(_ context.Context, _ store.Tx, ev domain.AttemptEnded, _ kernel.LeaseRef) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			f.own = append(f.own, ev)
			return nil
		}},
		Terminal: map[domain.KindName]app.TerminalHook{
			"job": f.onTerminal, "once": f.onTerminal, "branch": f.onTerminal, "keyed": f.onTerminal,
		},
	}
	f.st = f.rebuild()
	return f
}

// rebuild is a store on the same DB with the current f.opts.
func (f *fx) rebuild() *workdata.Store { return workdata.New(f.db, f.opts) }

func (f *fx) onTerminal(_ context.Context, tx store.Tx, _ domain.Item, ev domain.ItemTerminated, lease kernel.LeaseRef) error {
	err := f.db.Leases().Check(tx, lease)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.terms = append(f.terms, terminal{ev: ev, lease: lease, check: err})
	return nil
}

func (f *fx) endedFor(id domain.ItemID) []domain.AttemptEnded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.AttemptEnded
	for _, e := range f.ended {
		if e.ItemID == id {
			out = append(out, e)
		}
	}
	return out
}

// ownFor is the own attempt ends of id.
func (f *fx) ownFor(id domain.ItemID) []domain.AttemptEnded {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []domain.AttemptEnded
	for _, e := range f.own {
		if e.ItemID == id {
			out = append(out, e)
		}
	}
	return out
}

func (f *fx) termsFor(id domain.ItemID) []terminal {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []terminal
	for _, e := range f.terms {
		if e.ev.ItemID == id {
			out = append(out, e)
		}
	}
	return out
}

var keySeq struct {
	sync.Mutex
	n int
}

// key returns a dedupe key unique within the test binary.
func key(prefix string) domain.DedupeKey {
	keySeq.Lock()
	defer keySeq.Unlock()
	keySeq.n++
	return domain.DedupeKey(fmt.Sprintf("%s-%d", prefix, keySeq.n))
}

func (f *fx) enqueue(t *testing.T, kind domain.KindName, payload string) domain.ItemID {
	t.Helper()
	req := app.EnqueueReq{Kind: kind, Payload: []byte(payload), Due: f.clock.Now()}
	id, created, err := submit(t, f.db, f.st, f.clock, req)
	if err != nil || !created {
		t.Fatalf("Enqueue %s: created %v, err %v", kind, created, err)
	}
	return id
}

// submit enqueues req through a Queue on st in a Tx of its own.
func submit(t *testing.T, db store.DB, st *workdata.Store, clock kernel.Clock, req app.EnqueueReq) (id domain.ItemID, created bool, err error) {
	err = db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		id, created, err = app.NewQueue(st, clock).EnqueueTx(ctx, tx, req)
		return err
	})
	return id, created, err
}

// void voids ref through a Queue in a Tx of its own.
func (f *fx) void(t *testing.T, ref app.ItemRef) error {
	return f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		return app.NewQueue(f.st, f.clock).VoidTx(ctx, tx, ref)
	})
}

// try claims id as this process, Holding its FenceKey for the rest of the
// test when it succeeds.
func (f *fx) try(t *testing.T, id domain.ItemID) (app.AttemptInput, error) {
	t.Helper()
	it, _, err := f.st.Get(t.Context(), app.RefID(id))
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	return f.claim(t, id, specs[it.Kind()], "")
}

// claim claims id under spec. who "" leaves the attempt to this process;
// any other name hands it to a live process of that name, which kill
// ends: one DB handle is one process, so the others are its rows only.
func (f *fx) claim(t *testing.T, id domain.ItemID, spec domain.KindSpec, who string) (app.AttemptInput, error) {
	t.Helper()
	it, _, err := f.st.Get(t.Context(), app.RefID(id))
	if err != nil {
		return app.AttemptInput{}, err
	}
	held, done := f.db.Process().Hold(t.Context(), it.FenceKey())
	in, err := f.st.Acquire(held, id, f.clock.Now(), spec)
	if err != nil {
		done()
		return in, err
	}
	t.Cleanup(done)
	if who == "" {
		return in, nil
	}
	h := f.ghost(t, who)
	err = f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		if _, err := query.Of(tx).Exec(`UPDATE store_leases SET holder = ? WHERE key = ? AND gen = ?`, h, in.Lease.Key, in.Lease.Gen); err != nil {
			return err
		}
		_, err := query.Of(tx).Exec(`UPDATE work_items SET holder = ? WHERE id = ?`, h, string(id))
		return err
	})
	if err != nil {
		t.Fatalf("hand %s to %s: %v", id, who, err)
	}
	return in, nil
}

// acquire claims id as who (see claim) or fails the test.
func (f *fx) acquire(t *testing.T, id domain.ItemID, who string) app.AttemptInput {
	t.Helper()
	it, _, err := f.st.Get(t.Context(), app.RefID(id))
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	in, err := f.claim(t, id, specs[it.Kind()], who)
	if err != nil {
		t.Fatalf("Acquire %s for %q: %v", id, who, err)
	}
	return in
}

// ghost registers the live process who stands for, once.
func (f *fx) ghost(t *testing.T, who string) string {
	t.Helper()
	f.mu.Lock()
	h, ok := f.ghosts[who]
	if !ok {
		h = string(key("ghost-" + who))
		f.ghosts[who] = h
	}
	f.mu.Unlock()
	if !ok {
		err := f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(`INSERT INTO store_processes (holder, expires_at) VALUES (?, ?)`, h, time.Now().Add(time.Hour))
			return err
		})
		if err != nil {
			t.Fatalf("register %s: %v", who, err)
		}
	}
	return h
}

// kill expires who's liveness row, as a crash leaves it.
func (f *fx) kill(t *testing.T, who string) {
	t.Helper()
	h := f.ghost(t, who)
	err := f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE store_processes SET expires_at = ? WHERE holder = ?`, time.Now().Add(-time.Hour), h)
		return err
	})
	if err != nil {
		t.Fatalf("kill %s: %v", who, err)
	}
}

// ghostHolds makes the live process who the holder of key at the next gen.
func (f *fx) ghostHolds(t *testing.T, key, who string) {
	t.Helper()
	h := f.ghost(t, who)
	err := f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`UPDATE store_leases SET gen = gen + 1, holder = ? WHERE key = ?`, h, key)
		return err
	})
	if err != nil {
		t.Fatalf("%s holds %s: %v", who, key, err)
	}
}

// self is this process's identity.
func (f *fx) self() domain.HolderID { return domain.HolderID(f.db.Process().Holder()) }

func (f *fx) state(t *testing.T, id domain.ItemID) domain.ItemState {
	t.Helper()
	it, _, err := f.st.Get(t.Context(), app.RefID(id))
	if err != nil {
		t.Fatalf("Get %s: %v", id, err)
	}
	return it.State()
}

func TestStore(t *testing.T) {
	t.Parallel()
	ran := map[store.Engine]bool{}
	var mu sync.Mutex
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		mu.Lock()
		ran[db.Engine()] = true
		mu.Unlock()
		for _, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				c.fn(t, newFx(db))
			})
		}
	})
	if os.Getenv(matrix.DSNEnv) != "" && !ran[store.EnginePG] {
		t.Errorf("pg side did not run with %s set", matrix.DSNEnv)
	}
}

type testCase struct {
	name string
	fn   func(*testing.T, *fx)
}

var cases = slices.Concat(claimCases, commandCases)
