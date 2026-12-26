package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

// commandCases are what only the store shows of a command: its Hints,
// its Terminal hooks and its lease table; the rules run in worktest.
var commandCases = []testCase{
	{"MergedEnqueueHintsReady", testDedupeHint},
	{"VoidNeverStartedFenced", testVoidUnstarted},
	{"VoidUnstartedWhileKeyHeld", testVoidKeyHeld},
	{"VoidRefKeySupersededDoesNotVoidReplacement", testVoidRefKeySuperseded},
	{"VoidSoftRefusalLeavesLeaseGenUnchanged", testVoidSoftRefusalNoGenAdvance},
	{"VoidHardErrorNotMaskedByTxAborted", testVoidHardErrorNotMasked},
	{"PurgeForgetsLease", testPurge},
	{"LaterDueHintsItsTime", testLaterDueHints},
	{"LiveByKeyPrefix", testLiveByPrefix},
}

// testLiveByPrefix: LiveTx reads the live items of a kind under a key
// prefix, running and started as they are, and leaves out ended items,
// other kinds and other prefixes.
func testLiveByPrefix(t *testing.T, f *fx) {
	p := string(key("owner"))
	enq := func(kind domain.KindName, k string) domain.ItemID {
		var id domain.ItemID
		if err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
			id, _, err = f.st.EnqueueTx(ctx, tx, app.EnqueueReq{Kind: kind, Key: domain.DedupeKey(k), Payload: []byte(k), Due: f.clock.Now()},
				app.NewItemID(), f.clock.Now())
			return err
		}); err != nil {
			t.Fatal(err)
		}
		return id
	}
	queued := enq("job", p+"/a")
	running := enq("job", p+"/b")
	ended := enq("job", p+"/c")
	enq("once", p+"/d")
	enq("job", p+"x/e")
	a := f.acquire(t, running, "")
	e := f.acquire(t, ended, "")
	if _, err := f.st.End(t.Context(), e.No, e.Lease, succeeded(), f.clock.Now(), specs["job"]); err != nil {
		t.Fatal(err)
	}
	var got []app.LiveItem
	if err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
		got, err = f.st.LiveTx(ctx, tx, "job", p+"/")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	byID := map[domain.ItemID]app.LiveItem{}
	for _, it := range got {
		byID[it.ID] = it
	}
	if len(got) != 2 || byID[queued].Running || byID[queued].Started || !byID[running].Running || !byID[running].Started ||
		string(byID[queued].Payload) != p+"/a" || byID[running].Key != domain.DedupeKey(p+"/b") {
		t.Fatalf("live %+v", got)
	}
	_ = a

	// Multi-byte UTF-8 prefix must match by character count, not UTF-8 byte length.
	utfPrefix := "中文-" + p + "/"
	utfItem := enq("job", utfPrefix+"x")
	enq("job", "中文-"+p+"y/z")
	var utfGot []app.LiveItem
	if err := f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) (err error) {
		utfGot, err = f.st.LiveTx(ctx, tx, "job", utfPrefix)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if len(utfGot) != 1 || utfGot[0].ID != utfItem {
		t.Fatalf("live UTF-8 prefix %q = %+v, want [%s]", utfPrefix, utfGot, utfItem)
	}
}

// testDedupeHint: an Enqueue that wakes the live item under its key to
// now hints ready.
func testDedupeHint(t *testing.T, f *fx) {
	k := key("dd")
	ready := f.db.Hints().Subscribe(t.Context(), app.TopicReady)
	now := f.clock.Now()
	req := app.EnqueueReq{Kind: "job", Key: k, Payload: []byte("first"), Due: now.Add(time.Hour)}
	if _, _, err := submit(t, f.db, f.st, f.clock, req); err != nil {
		t.Fatalf("first Enqueue: %v", err)
	}
	waitHint(t, ready, "ready for the first enqueue")
	req.Due = now
	if _, created, err := submit(t, f.db, f.st, f.clock, req); err != nil || created {
		t.Fatalf("second Enqueue = %v, %v; want the live item", created, err)
	}
	h := waitHint(t, ready, "ready after a wake to now")
	if at, err := app.DecodeReady(h.Payload); err != nil || !at.Equal(now) {
		t.Fatalf("ready Hint due %v, %v; want %v", at, err, now)
	}
}

func waitHint(t *testing.T, ch <-chan store.Hint, what string) store.Hint {
	t.Helper()
	select {
	case h := <-ch:
		return h
	case <-time.After(5 * time.Second):
		t.Fatalf("no Hint: %s", what)
	}
	return store.Hint{}
}

// testVoidUnstarted: a void runs the Terminal hook once, fenced by a
// lease it releases in the same Tx.
func testVoidUnstarted(t *testing.T, f *fx) {
	id := f.enqueue(t, "job", "p")
	if err := f.void(t, app.RefID(id)); err != nil {
		t.Fatalf("Void: %v", err)
	}
	if st := f.state(t, id); st != domain.Cancelled {
		t.Fatalf("state %v, want Cancelled", st)
	}
	terms := f.termsFor(id)
	if len(terms) != 1 || terms[0].check != nil || terms[0].ev.State != domain.Cancelled {
		t.Fatalf("Terminal hooks = %+v; want one fenced Cancelled call", terms)
	}
	err := f.db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		got, err := f.db.Leases().Get(rh, terms[0].lease.Key)
		if err == nil && (len(got) != 1 || got[0].Holder != "") {
			t.Errorf("void lease %+v left held", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

// testVoidKeyHeld: a never-started item whose FenceKey another item holds
// is refused and stays Scheduled; its first attempt runs as any other.
func testVoidKeyHeld(t *testing.T, f *fx) {
	br := string(key("br"))
	first := f.enqueue(t, "branch", br)
	queued := f.enqueue(t, "branch", br)
	a := f.acquire(t, first, "")
	if err := f.void(t, app.RefID(queued)); !errors.Is(err, domain.ErrNotVoidable) {
		t.Fatalf("Void queued err = %v, want ErrNotVoidable while the key is held", err)
	}
	if st := f.state(t, queued); st != domain.Scheduled || len(f.termsFor(queued)) != 0 {
		t.Fatalf("queued item %v with %d terminal calls; want Scheduled, none", st, len(f.termsFor(queued)))
	}
	if _, err := f.st.End(t.Context(), a.No, a.Lease, succeeded(), f.clock.Now(), specs["branch"]); err != nil {
		t.Fatalf("End first: %v", err)
	}
	b := f.acquire(t, queued, "")
	if st, err := f.st.End(t.Context(), b.No, b.Lease, succeeded(), f.clock.Now(), specs["branch"]); err != nil || st != domain.Succeeded {
		t.Fatalf("End queued = %v, %v; want Succeeded", st, err)
	}
}

// hookLeases runs beforeAcquire right before delegating Leases.Acquire.
type hookLeases struct {
	store.Leases
	beforeAcquire func(key string)
}

func (l *hookLeases) Acquire(tx store.Tx, key string, opts ...store.AcquireOption) (kernel.LeaseRef, error) {
	if l.beforeAcquire != nil {
		l.beforeAcquire(key)
	}
	return l.Leases.Acquire(tx, key, opts...)
}

func (l *hookLeases) WithTransient(tx store.Tx, key string, fn func(kernel.LeaseRef) error) error {
	if l.beforeAcquire != nil {
		l.beforeAcquire(key)
	}
	return l.Leases.WithTransient(tx, key, fn)
}

type hookDB struct {
	store.DB
	leases *hookLeases
}

func (d *hookDB) Leases() store.Leases { return d.leases }

// testVoidRefKeySuperseded: if the item loaded unlocked by RefKey finishes and
// is replaced by a new item under the same key before Acquire, VoidTx must
// refuse with ErrTerminal rather than voiding the replacement under the old
// item's fence key.
func testVoidRefKeySuperseded(t *testing.T, f *fx) {
	if f.db.Engine() != store.EnginePG {
		return
	}
	dk := key("superseded")
	first, _, err := submit(t, f.db, f.st, f.clock, app.EnqueueReq{Kind: "job", Key: dk, Payload: []byte("v1"), Due: f.clock.Now()})
	if err != nil {
		t.Fatal(err)
	}
	var replacement domain.ItemID
	ran := false
	hdb := &hookDB{
		DB: f.db,
		leases: &hookLeases{
			Leases: f.db.Leases(),
			beforeAcquire: func(string) {
				if ran {
					return
				}
				ran = true
				a := f.acquire(t, first, "")
				if _, err := f.st.End(t.Context(), a.No, a.Lease, succeeded(), f.clock.Now(), specs["job"]); err != nil {
					t.Errorf("End first: %v", err)
					return
				}
				var cerr error
				replacement, _, cerr = submit(t, f.db, f.st, f.clock, app.EnqueueReq{Kind: "job", Key: dk, Payload: []byte("v2"), Due: f.clock.Now()})
				if cerr != nil {
					t.Errorf("Enqueue replacement: %v", cerr)
				}
			},
		},
	}
	st := workdata.New(hdb, f.opts)
	err = hdb.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		return st.VoidTx(ctx, tx, app.RefKey("job", dk), f.clock.Now())
	})
	if !errors.Is(err, domain.ErrTerminal) {
		t.Fatalf("VoidTx after RefKey replacement = %v, want ErrTerminal", err)
	}
	if replacement == "" || f.state(t, replacement) != domain.Scheduled {
		t.Fatalf("replacement %s state = %v, want Scheduled (untouched)", replacement, f.state(t, replacement))
	}
}

// testVoidSoftRefusalNoGenAdvance: when an item becomes non-voidable between
// the unlocked read and the locked check (after Acquire), VoidTx rolls back
// its Acquire savepoint so committing the caller's Tx (e.g. after WakeTx)
// leaves no stale gen advance in store_leases.
func testVoidSoftRefusalNoGenAdvance(t *testing.T, f *fx) {
	if f.db.Engine() != store.EnginePG {
		return
	}
	id := f.enqueue(t, "job", "soft-refusal")
	it, _, err := f.st.Get(t.Context(), app.RefID(id))
	if err != nil {
		t.Fatal(err)
	}
	var genBefore int64
	ran := false
	hdb := &hookDB{
		DB: f.db,
		leases: &hookLeases{
			Leases: f.db.Leases(),
			beforeAcquire: func(string) {
				if ran {
					return
				}
				ran = true
				a := f.acquire(t, id, "")
				if _, err := f.st.End(t.Context(), a.No, a.Lease, domain.Outcome{Kind: domain.OutcomeParked}, f.clock.Now(), specs["job"]); err != nil {
					t.Errorf("End parked: %v", err)
				}
				genBefore = a.Lease.Gen
			},
		},
	}
	st := workdata.New(hdb, f.opts)
	var voidErr error
	err = hdb.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		voidErr = st.VoidTx(ctx, tx, app.RefID(id), f.clock.Now())
		if errors.Is(voidErr, domain.ErrNotVoidable) {
			return st.WakeTx(ctx, tx, app.RefID(id), f.clock.Now(), f.clock.Now())
		}
		return voidErr
	})
	if err != nil {
		t.Fatalf("InTx(VoidTx -> WakeTx) = %v, want nil", err)
	}
	if !errors.Is(voidErr, domain.ErrNotVoidable) {
		t.Fatalf("VoidTx = %v, want ErrNotVoidable", voidErr)
	}
	infos, err := leases(t, f, it.FenceKey())
	if err != nil || len(infos) != 1 || infos[0].Ref.Gen != genBefore || infos[0].Holder != "" {
		t.Fatalf("lease after soft refusal = %+v, %v; want gen=%d unheld", infos, err, genBefore)
	}
	if st := f.state(t, id); st != domain.Scheduled {
		t.Fatalf("state after WakeTx = %v, want Scheduled", st)
	}
}

// testVoidHardErrorNotMasked: if a Terminal hook aborts the Tx with a DB error,
// VoidTx returns that underlying error rather than masking it with ErrTxAborted
// from Release.
func testVoidHardErrorNotMasked(t *testing.T, f *fx) {
	id := f.enqueue(t, "job", "hard-err")
	opts := f.opts
	opts.Terminal = map[domain.KindName]app.TerminalHook{
		"job": func(_ context.Context, tx store.Tx, _ domain.Item, _ domain.ItemTerminated, _ kernel.LeaseRef) error {
			// Execute invalid SQL to abort tx with a hard DB error.
			_, err := query.Of(tx).Exec(`SELECT * FROM nonexistent_table_for_void_test`)
			return err
		},
	}
	st := workdata.New(f.db, opts)
	var verr error
	_ = f.db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		verr = st.VoidTx(ctx, tx, app.RefID(id), f.clock.Now())
		return verr
	})
	if verr == nil {
		t.Fatal("VoidTx = nil, want hard SQL error from Terminal hook")
	}
	if errors.Is(verr, store.ErrTxAborted) {
		t.Fatalf("VoidTx masked hook error with ErrTxAborted: %v", verr)
	}
}

func testPurge(t *testing.T, f *fx) {
	done := f.enqueue(t, "job", "p")
	a := f.acquire(t, done, "")
	if _, err := f.st.End(t.Context(), a.No, a.Lease, succeeded(), f.clock.Now(), specs["job"]); err != nil {
		t.Fatalf("End: %v", err)
	}
	held := f.enqueue(t, "job", "p")
	b := f.acquire(t, held, "")
	if _, err := f.st.End(t.Context(), b.No, b.Lease, succeeded(), f.clock.Now(), specs["job"]); err != nil {
		t.Fatalf("End: %v", err)
	}
	f.ghostHolds(t, b.Lease.Key, "someone")
	n, err := f.st.Purge(t.Context(), f.clock.Now(), specs, 1000)
	if err != nil || n != 0 {
		t.Fatalf("Purge within retention = %d, %v; want 0", n, err)
	}
	f.clock.AdvanceTo(f.clock.Now().Add(2 * time.Hour))
	if _, err := f.st.Purge(t.Context(), f.clock.Now(), specs, 1000); err != nil {
		t.Fatalf("Purge: %v", err)
	}
	if _, _, err := f.st.Get(t.Context(), app.RefID(done)); !errors.Is(err, app.ErrNotFound) {
		t.Errorf("purged item: Get err = %v, want ErrNotFound", err)
	}
	err = f.db.Read(t.Context(), func(_ context.Context, rh store.Snapshot) error {
		got, err := f.db.Leases().Get(rh, a.Lease.Key)
		if err == nil && len(got) != 0 {
			t.Errorf("purged item's lease: Get = %+v, want it forgotten", got)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, recs, err := f.st.Get(t.Context(), app.RefID(held)); err != nil || len(recs) != 1 {
		t.Errorf("item with a held key: Get = %d records, %v; want kept", len(recs), err)
	}
}

// An enqueue due later and a retry backoff each publish the ready Hint
// with their due time, so a claim loop on any process arms its timer for
// them instead of waiting for the fallback poll.
func testLaterDueHints(t *testing.T, f *fx) {
	ready := f.db.Hints().Subscribe(t.Context(), app.TopicReady)
	due := f.clock.Now().Add(time.Minute).UTC().Truncate(time.Microsecond)
	_, created, err := submit(t, f.db, f.st, f.clock, app.EnqueueReq{Kind: "job", Key: key("later"), Payload: []byte("p"), Due: due})
	if err != nil || !created {
		t.Fatalf("Enqueue = %v, %v", created, err)
	}
	h := waitHint(t, ready, "ready for an enqueue due later")
	if at, err := app.DecodeReady(h.Payload); err != nil || !at.Equal(due) {
		t.Fatalf("ready Hint due %v, %v; want %v", at, err, due)
	}
	id := f.enqueue(t, "job", "retry")
	waitHint(t, ready, "ready for an enqueue due now")
	a := f.acquire(t, id, "")
	st, err := f.st.End(t.Context(), a.No, a.Lease, domain.Outcome{Kind: domain.OutcomeFailed, Retryable: true},
		f.clock.Now(), specs["job"])
	if err != nil || st != domain.Scheduled {
		t.Fatalf("End(retryable) = %v, %v; want Scheduled", st, err)
	}
	h = waitHint(t, ready, "ready for a retry backoff")
	it, _, _ := f.st.Get(t.Context(), app.RefID(id))
	if at, err := app.DecodeReady(h.Payload); err != nil || !at.Equal(it.Due()) || !it.Due().After(f.clock.Now()) {
		t.Fatalf("retry Hint due %v, %v; item due %v", at, err, it.Due())
	}
}
