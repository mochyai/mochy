package data_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

const (
	stormItems  = 5000
	stormKinds  = 10
	stormGroups = 50 // fence keys the shared kinds' items are spread over
	stormTTL    = 3 * time.Second
	stormWork   = 2 * time.Millisecond
)

// stormKind is kind i; the first half share fence keys by payload group.
func stormKind(i int) domain.KindName { return domain.KindName(fmt.Sprintf("storm%d", i)) }

func stormSpecs() map[domain.KindName]domain.KindSpec {
	specs := map[domain.KindName]domain.KindSpec{}
	for i := range stormKinds {
		s := domain.KindSpec{MaxAttempts: 5, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: 10 * time.Second},
			Timeout: time.Minute, Retention: time.Hour}
		if i < stormKinds/2 {
			s.FenceKey = func(_ domain.ItemID, p []byte) string { return "shared:" + string(p) }
		}
		specs[stormKind(i)] = s
	}
	return specs
}

// stormItem is the kind and payload of item i: the shared kinds' payload
// is a group, so items of different kinds contend for one key.
func stormItem(i int) (domain.KindName, string) {
	k := i % stormKinds
	if k < stormKinds/2 {
		return stormKind(k), fmt.Sprintf("g%d", (i/stormKinds)%stormGroups)
	}
	return stormKind(k), fmt.Sprintf("p%d", i)
}

// stormProc is one process: its own DB handle, so its own liveness row.
type stormProc struct {
	name   string
	db     store.DB
	st     *workdata.Store
	p      *app.Process
	holder string
	cancel context.CancelFunc
	done   chan struct{}

	// held is the first item this process ran, which its handler keeps
	// running until the process is killed or drained.
	holds  bool
	took   atomic.Bool
	held   chan domain.ItemID
	closer sync.Once
}

func (pr *stormProc) close() { pr.closer.Do(func() { _ = pr.db.Close() }) }

// storm is what the processes' handlers share.
type storm struct {
	mu      sync.Mutex
	live    map[string]int // fence key -> handlers running on it now
	overlap []string
}

func (s *storm) enter(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[key]++
	if s.live[key] > 1 {
		s.overlap = append(s.overlap, key)
	}
}

func (s *storm) leave(key string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.live[key]--
}

// handler runs an item for pr: a short piece of work, or, for the one item
// pr holds, until the process is killed (ctx ends) or drained (Yield).
func (s *storm) handler(pr *stormProc) app.Handler {
	return handlerFunc(func(ctx context.Context, in app.AttemptInput) domain.Outcome {
		s.enter(in.Lease.Key)
		defer s.leave(in.Lease.Key)
		wait := time.After(stormWork)
		if pr.holds && pr.took.CompareAndSwap(false, true) {
			pr.held <- in.ItemID
			wait = nil
		}
		select {
		case <-wait:
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		case <-ctx.Done():
		case <-in.Yield:
		}
		return domain.Outcome{Kind: domain.OutcomeYielded}
	})
}

func newStormProc(t *testing.T, s *storm, dsn, name string, holds bool) *stormProc {
	t.Helper()
	db, err := matrix.OpenWith(store.EnginePG, nil)(t.Context(), dsn, []store.Migrations{workdata.Migrations()})
	if err != nil {
		t.Fatalf("open %s: %v", name, err)
	}
	specs := stormSpecs()
	st := workdata.New(db, workdata.Options{Kinds: func(k domain.KindName) (domain.KindSpec, error) {
		if sp, ok := specs[k]; ok {
			return sp, nil
		}
		return domain.KindSpec{}, domain.ErrUnknownKind
	}})
	pr := &stormProc{name: name, db: db, st: st, holder: db.Process().Holder(), holds: holds, held: make(chan domain.ItemID, 1),
		p: app.NewProcess(db.Process(), app.Options{Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})}
	t.Cleanup(pr.close)
	reg := app.NewRegistry()
	for k, sp := range specs {
		if err := reg.Register(app.KindReg{Name: k, Spec: sp, Handler: s.handler(pr), MaxConcurrent: 8}); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	pr.cancel, pr.done = cancel, make(chan struct{})
	clock := wallclock.Clock{}
	go func() {
		defer close(pr.done)
		app.ClaimLoop{Items: st, Hints: db.Hints(), Clock: clock, Kinds: reg, Process: pr.p,
			Attempt: app.RunAttempt{Items: st, Clock: clock, Process: pr.p}}.Run(ctx)
	}()
	t.Cleanup(func() { cancel(); <-pr.done })
	return pr
}

// stormSucceeded is how many items are Succeeded, read through db.
// A transient MaxTxDuration timeout while workers saturate the 8-conn pool
// returns -1 so stormProgress retries on the next poll tick instead of
// aborting prematurely; sustained timeouts still fail at testkit.Patience.
func stormSucceeded(t *testing.T, db store.DB) int {
	t.Helper()
	var n int
	err := db.Read(t.Context(), func(_ context.Context, q store.Snapshot) error {
		return query.Of(q).QueryRow(`SELECT count(*) FROM work_items WHERE state = ?`, int(domain.Succeeded)).Scan(&n)
	})
	if errors.Is(err, context.DeadlineExceeded) {
		return -1
	}
	if err != nil {
		t.Fatalf("count succeeded: %v", err)
	}
	return n
}

// stormProgress waits until count reaches target. It has no deadline of its
// own, so a large run is not cut off by its size: it fails when count stays
// where it is for testkit.Patience, which is a stall, not slowness.
func stormProgress(t *testing.T, what string, target int, count func() int) {
	t.Helper()
	before := 0
	for {
		if cur := count(); cur > before {
			before = cur
		}
		if before >= target {
			return
		}
		testkit.Eventually(t, fmt.Sprintf("%s: progress past %d of %d", what, before, target), testkit.Patience,
			func() bool { return count() > before })
	}
}

// enqueueStorm seeds the full backlog through a dedicated handle on baseDSN
// (with default MaxTxDuration, uncontended by the 4 storm processes' pools),
// then retires and removes its setup liveness row before the storm starts.
func enqueueStorm(t *testing.T, baseDSN string, n int) {
	t.Helper()
	db, err := matrix.OpenWith(store.EnginePG, nil)(t.Context(), baseDSN, []store.Migrations{workdata.Migrations()})
	if err != nil {
		t.Fatalf("open enqueue handle: %v", err)
	}
	defer func() { _ = db.Close() }()
	specs := stormSpecs()
	st := workdata.New(db, workdata.Options{Kinds: func(k domain.KindName) (domain.KindSpec, error) {
		if sp, ok := specs[k]; ok {
			return sp, nil
		}
		return domain.KindSpec{}, domain.ErrUnknownKind
	}})
	q := app.NewQueue(st, wallclock.Clock{})
	for from := 0; from < n; from += 100 {
		err := db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
			for i := from; i < min(from+100, n); i++ {
				kind, payload := stormItem(i)
				if _, _, err := q.EnqueueTx(ctx, tx, app.EnqueueReq{Kind: kind, Payload: []byte(payload)}); err != nil {
					return err
				}
			}
			return nil
		})
		if err != nil {
			t.Fatalf("enqueue from %d: %v", from, err)
		}
	}
	holder := db.Process().Holder()
	if err := db.Process().Retire(t.Context()); err != nil {
		t.Fatalf("retire enqueue handle: %v", err)
	}
	if err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
		_, err := query.Of(tx).Exec(`DELETE FROM store_processes WHERE holder = ?`, holder)
		return err
	}); err != nil {
		t.Fatalf("delete enqueue liveness row: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close enqueue handle: %v", err)
	}
}

// TestClaimStormFourProcesses: four processes on one PG claim a
// backlog of items of ten kinds, half of them contending for shared fence
// keys; one process is crashed at 30%, another drained at 40%. Every item
// ends Succeeded exactly once with a contiguous attempt log, no two
// attempts ever shared a key at one gen, no handler ran beside another on
// one key, and the backlog drains without a stall. Processes are separate
// DB handles, so each has its own liveness row; this needs PG's rows and
// locks, which is why it has no SQLite leg.
func TestClaimStormFourProcesses(t *testing.T) {
	t.Run("pg", func(t *testing.T) {
		const n = stormItems
		baseDSN := matrix.PGDatabase(t)
		enqueueStorm(t, baseDSN, n)
		dsn := baseDSN + "&liveness_ttl=" + stormTTL.String() + "&max_conns=8"
		s := &storm{live: map[string]int{}}
		killed, drained := newStormProc(t, s, dsn, "killed", true), newStormProc(t, s, dsn, "drained", true)
		a, b := newStormProc(t, s, dsn, "a", false), newStormProc(t, s, dsn, "b", false)
		t.Cleanup(func() { dumpStorm(t, b.db, killed, drained, a, b) })
		done := func() int { return stormSucceeded(t, b.db) }

		var killedItem, drainedItem domain.ItemID
		for _, h := range []struct {
			pr   *stormProc
			item *domain.ItemID
		}{{killed, &killedItem}, {drained, &drainedItem}} {
			select {
			case *h.item = <-h.pr.held:
			case <-time.After(testkit.Patience):
				t.Fatalf("%s never ran an item", h.pr.name)
			}
		}

		stormProgress(t, "up to the crash", n*30/100, done)
		killed.close() // no Retire: its liveness row stays until it expires
		killed.cancel()
		<-killed.done

		stormProgress(t, "up to the drain", n*40/100, done)
		if forced := (app.Drain{Process: drained.p}).Do(t.Context(), testkit.Patience); forced != 0 {
			t.Fatalf("drain forced %d attempts, want every handler to yield", forced)
		}
		if err := drained.db.Process().Retire(t.Context()); err != nil {
			t.Fatalf("retire: %v", err)
		}
		drained.cancel()
		<-drained.done
		drained.close()

		stormProgress(t, "to the end", n, done)
		verifyStorm(t, s, b, n, killed, drained, killedItem, drainedItem)
	})
}

// dumpStorm logs where the backlog stands when the run failed: items by
// state, the Running ones by holder, the Scheduled ones whose key a live
// holder keeps, and each process's liveness.
func dumpStorm(t *testing.T, db store.DB, procs ...*stormProc) {
	if !t.Failed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), testkit.Patience)
	defer cancel()
	for _, pr := range procs {
		t.Logf("process %s holder %s", pr.name, pr.holder)
	}
	for _, q := range []string{
		`SELECT 'state ' || state, count(*) FROM work_items GROUP BY state`,
		`SELECT 'running by ' || holder, count(*) FROM work_items WHERE state = 2 GROUP BY holder`,
		`SELECT 'scheduled and due, key held', count(*) FROM work_items i WHERE state = 1 AND due <= now()
			AND EXISTS (SELECT 1 FROM store_leases l WHERE l.key = i.fence_key AND l.holder <> '')`,
		`SELECT 'scheduled and due, key free', count(*) FROM work_items i WHERE state = 1 AND due <= now()
			AND NOT EXISTS (SELECT 1 FROM store_leases l WHERE l.key = i.fence_key AND l.holder <> '')`,
		`SELECT 'live ' || holder || ' for ' || round(extract(epoch FROM expires_at - now())::numeric, 1) || 's', 1 FROM store_processes`,
	} {
		err := db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			rows, err := query.Of(sn).Query(q)
			if err != nil {
				return err
			}
			defer rows.Close()
			for rows.Next() {
				var what string
				var n int
				if err := rows.Scan(&what, &n); err != nil {
					return err
				}
				t.Logf("  %s: %d", what, n)
			}
			return rows.Err()
		})
		if err != nil {
			t.Logf("dump %q: %v", q, err)
		}
	}
}

// verifyStorm checks what the run left in the store and in the handlers.
func verifyStorm(t *testing.T, s *storm, pr *stormProc, n int, killed, drained *stormProc, killedItem, drainedItem domain.ItemID) {
	t.Helper()
	var ids []domain.ItemID
	err := pr.db.Read(t.Context(), func(_ context.Context, q store.Snapshot) error {
		rows, err := query.Of(q).Query(`SELECT id FROM work_items`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id domain.ItemID
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != n {
		t.Fatalf("%d items, enqueued %d", len(ids), n)
	}
	type fetched struct {
		id   domain.ItemID
		it   domain.Item
		recs []domain.AttemptRecord
		err  error
	}
	results := make([]fetched, len(ids))
	const workers = 8
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(ids) {
					return
				}
				id := ids[idx]
				it, recs, err := pr.st.Get(t.Context(), app.RefID(id))
				if err != nil {
					results[idx] = fetched{id: id, err: err}
					continue
				}
				results[idx] = fetched{id: id, it: it, recs: recs}
			}
		}()
	}
	wg.Wait()

	type keyGen struct {
		key string
		gen int64
	}
	gens := make(map[keyGen]domain.ItemID, len(ids))
	abandonedBy, yieldedBy := map[domain.ItemID]domain.HolderID{}, map[domain.ItemID]domain.HolderID{}
	for _, r := range results {
		if r.err != nil {
			t.Fatalf("Get %s: %v", r.id, r.err)
		}
		id, snap, recs := r.id, r.it.Snapshot(), r.recs
		if snap.State != domain.Succeeded {
			t.Fatalf("item %s is %v, want Succeeded", id, snap.State)
		}
		succeeded := 0
		for i, rec := range recs {
			if rec.No != domain.AttemptNo(i+1) {
				t.Fatalf("item %s record %d has No %d: the attempt log is not contiguous: %+v", id, i, rec.No, recs)
			}
			k := keyGen{snap.FenceKey, rec.LeaseGen}
			if other, dup := gens[k]; dup {
				t.Fatalf("items %s and %s both ran under %s at gen %d", other, id, k.key, k.gen)
			}
			gens[k] = id
			switch rec.Outcome.Kind {
			case domain.OutcomeSucceeded:
				succeeded++
			case domain.OutcomeAbandoned:
				abandonedBy[id] = rec.Holder
			case domain.OutcomeYielded:
				yieldedBy[id] = rec.Holder
			default:
				t.Fatalf("item %s attempt %d ended %v; no handler fails here", id, rec.No, rec.Outcome.Kind)
			}
		}
		if len(recs) == 0 {
			t.Fatalf("item %s has no attempt records", id)
		}
		if last := recs[len(recs)-1]; succeeded != 1 || last.Outcome.Kind != domain.OutcomeSucceeded {
			t.Fatalf("item %s: %d Succeeded records, last %v; want exactly one, and last: %+v", id, succeeded, last.Outcome.Kind, recs)
		}
	}
	if abandonedBy[killedItem] != domain.HolderID(killed.holder) {
		t.Errorf("crashed process's item %s: abandoned by %q, want %q", killedItem, abandonedBy[killedItem], killed.holder)
	}
	if yieldedBy[drainedItem] != domain.HolderID(drained.holder) {
		t.Errorf("drained process's item %s: yielded by %q, want %q", drainedItem, yieldedBy[drainedItem], drained.holder)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.overlap) > 0 {
		t.Errorf("handlers ran beside each other on keys %v", s.overlap)
	}
}
