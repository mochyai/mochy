package app

import (
	"context"
	"errors"
	"sort"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	"github.com/mochyai/mochy/internal/work/domain"
)

func TestResyncRecoversLargeOrphanBacklogWithHandlersBlocked(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = OrphanBatchSize + 1
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		started := make(chan AttemptInput, count)
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			started <- in
			<-gate
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), count)
		ids := make([]domain.ItemID, 0, count)
		for range count {
			id := e.enqueue(t, "")
			e.orphan(t, id)
			ids = append(ids, id)
		}

		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		e.hints.resync()
		synctest.Wait()

		got := drainAttemptStarts(started)
		if len(got) != count {
			t.Fatalf("one Resync started %d of %d orphan attempts while handlers were blocked", len(got), count)
		}
		seen := make(map[domain.ItemID]bool, count)
		for _, in := range got {
			if in.No != 2 {
				t.Errorf("orphan %s ran attempt %d, want takeover attempt 2", in.ItemID, in.No)
			}
			if seen[in.ItemID] {
				t.Errorf("orphan %s started more than once", in.ItemID)
			}
			seen[in.ItemID] = true
		}
		for _, id := range ids {
			if !seen[id] {
				t.Errorf("orphan %s was not recovered by the Resync", id)
			}
		}

		release()
		synctest.Wait()
		for _, id := range ids {
			if s := e.items.item(id); s.State != domain.Succeeded || s.No != 2 {
				t.Errorf("orphan %s ended at state %v attempt %d, want Succeeded attempt 2", id, s.State, s.No)
			}
		}
	})
}

func TestResyncKeepsOrphanBehindRegisteredActiveTasks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const activeCount = OrphanBatchSize
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		started := make(chan AttemptInput, activeCount+1)
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			started <- in
			<-gate
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), activeCount+1)
		active := make([]domain.ItemID, 0, activeCount)
		for range activeCount {
			active = append(active, e.enqueue(t, ""))
		}
		ordered := &orderedOrphanItems{Items: e.items, fake: e.items, prioritize: active}
		l := e.loop(e.process("h1"))
		l.Items = ordered
		runClaimLoop(t, l)
		synctest.Wait()
		if got := drainAttemptStarts(started); len(got) != activeCount {
			t.Fatalf("started %d active handlers, want %d", len(got), activeCount)
		}

		orphan := e.enqueue(t, "")
		e.orphan(t, orphan)
		e.hints.resync()
		synctest.Wait()
		got := drainAttemptStarts(started)
		if len(got) != 1 || got[0].ItemID != orphan || got[0].No != 2 {
			t.Fatalf("with 256 registered handlers still blocked, started %+v; want only orphan %s attempt 2", got, orphan)
		}
		for _, id := range active {
			if s := e.items.item(id); s.State != domain.Running || s.No != 1 {
				t.Fatalf("active item %s changed to state %v attempt %d before its handler returned", id, s.State, s.No)
			}
		}

		release()
		synctest.Wait()
		if got := drainAttemptStarts(started); len(got) != 0 {
			t.Fatalf("started extra handlers after releasing the active tasks: %+v", got)
		}
		for _, id := range active {
			if s := e.items.item(id); s.State != domain.Succeeded || s.No != 1 {
				t.Errorf("live item %s ended at state %v attempt %d, want one successful attempt", id, s.State, s.No)
			}
		}
		if s := e.items.item(orphan); s.State != domain.Succeeded || s.No != 2 {
			t.Errorf("orphan ended at state %v attempt %d, want Succeeded attempt 2", s.State, s.No)
		}
	})
}

func TestClaimingItemsDoNotConsumeOrphanPage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const claimingCount = OrphanBatchSize
		e := newEnv(t, noop, claimingCount+1)
		p := e.process("h1")
		ordered := &orderedOrphanItems{Items: e.items, fake: e.items}
		l := e.loop(p)
		l.Items = ordered
		runClaimLoop(t, l)
		synctest.Wait()

		claiming := make([]domain.ItemID, 0, claimingCount)
		for range claimingCount {
			claiming = append(claiming, e.enqueue(t, ""))
		}
		ordered.prioritize = append(ordered.prioritize, claiming...)
		orphan := e.enqueue(t, "")
		e.orphan(t, orphan)

		claimed := make([]domain.ItemID, 0, claimingCount)
		t.Cleanup(func() {
			for _, id := range claimed {
				p.giveBack("k", id, false)
			}
		})
		for _, id := range claiming {
			run, ok := p.take("k", id)
			if !ok {
				t.Fatalf("could not reserve a claim for %s", id)
			}
			claimed = append(claimed, id)
			held, release := p.live.Hold(run, e.items.fence(id))
			if _, err := e.items.Acquire(held, id, e.clock.Now(), testKindSpec()); err != nil {
				release()
				t.Fatalf("committing claim for %s: %v", id, err)
			}
			release()
			fence := e.items.fence(id)
			e.items.mu.Lock()
			e.items.leases[fence].held = false
			e.items.orphanOf = "h1"
			e.items.mu.Unlock()
		}

		e.hints.resync()
		synctest.Wait()
		if s := e.items.item(orphan); s.State != domain.Succeeded || s.No != 2 {
			t.Fatalf("orphan beyond the locally claimed page ended at state %v attempt %d, want Succeeded attempt 2", s.State, s.No)
		}
		for _, id := range claiming {
			if s := e.items.item(id); s.State != domain.Running || s.No != 1 {
				t.Fatalf("unregistered local claim %s changed to state %v attempt %d", id, s.State, s.No)
			}
		}
	})
}

func TestOrphanRecoveryResumesWhenSlotFrees(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		started := make(chan AttemptInput, 2)
		e := newEnv(t, handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			started <- in
			<-gate
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		}), 1)
		ids := []domain.ItemID{e.enqueue(t, ""), e.enqueue(t, "")}
		for _, id := range ids {
			e.orphan(t, id)
		}
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		e.hints.resync()
		synctest.Wait()
		first := drainAttemptStarts(started)
		if len(first) != 1 || first[0].No != 2 {
			t.Fatalf("first recovery wave started %+v, want one takeover attempt", first)
		}

		release()
		synctest.Wait()
		second := drainAttemptStarts(started)
		if len(second) != 1 || second[0].No != 2 || second[0].ItemID == first[0].ItemID {
			t.Fatalf("after the slot freed, started %+v; want the other orphan without another Resync", second)
		}
		for _, id := range ids {
			if s := e.items.item(id); s.State != domain.Succeeded || s.No != 2 {
				t.Errorf("orphan %s ended at state %v attempt %d, want Succeeded attempt 2", id, s.State, s.No)
			}
		}
	})
}

func TestOrphanRecoveryRereadsAfterActiveClaimFinishesDuringRead(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newEnv(t, noop, 2)
		id := e.enqueue(t, "")
		e.orphan(t, id)
		p := e.process("h1")
		l := e.loop(p)
		l.Items = &activeChangingOrphanItems{Items: e.items, process: p, kind: "k", id: id}
		runClaimLoop(t, l)
		synctest.Wait()
		if _, ok := p.take("k", id); !ok {
			t.Fatal("could not reserve the active snapshot item")
		}
		e.hints.resync()
		synctest.Wait()
		if s := e.items.item(id); s.State != domain.Succeeded || s.No != 2 {
			t.Fatalf("orphan ended at state %v attempt %d, want recovery after the active claim finished during read", s.State, s.No)
		}
	})
}

type activeChangingOrphanItems struct {
	Items
	process *Process
	kind    domain.KindName
	id      domain.ItemID
	once    sync.Once
}

func (a *activeChangingOrphanItems) Orphans(ctx context.Context, kinds []domain.KindName, active []domain.ItemID) (OrphanBatch, error) {
	batch, err := a.Items.Orphans(ctx, kinds, active)
	a.once.Do(func() { a.process.giveBack(a.kind, a.id, true) })
	return batch, err
}

func TestFreeKindOrphansAreNotHiddenByBusyKindBacklog(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const busyOrphanCount = OrphanBatchSize + 1
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		started := make(chan AttemptInput, 2)
		var blocker, freeOrphan domain.ItemID
		handler := handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			if in.ItemID == blocker || in.ItemID == freeOrphan {
				started <- in
				<-gate
			}
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		})
		e := newKindsEnv(t, handler, KindReg{Name: "busy", Spec: testKindSpec(), MaxConcurrent: 1}, KindReg{Name: "free", Spec: testKindSpec(), MaxConcurrent: 1})
		blocker = enqueueKind(t, e, "busy")
		busyOrphans := make([]domain.ItemID, 0, busyOrphanCount)
		for range busyOrphanCount {
			busyOrphans = append(busyOrphans, enqueueKind(t, e, "busy"))
		}
		freeOrphan = enqueueKind(t, e, "free")
		for _, id := range busyOrphans {
			e.orphan(t, id)
		}
		e.orphan(t, freeOrphan)
		ordered := &orderedOrphanItems{Items: e.items, fake: e.items, prioritize: busyOrphans}
		l := e.loop(e.process("h1"))
		l.Items = ordered
		runClaimLoop(t, l)
		synctest.Wait()
		if first := drainAttemptStarts(started); len(first) != 1 || first[0].ItemID != blocker {
			t.Fatalf("initial handler starts %+v, want only busy-kind blocker %s", first, blocker)
		}
		e.hints.resync()
		synctest.Wait()
		got := drainAttemptStarts(started)
		if len(got) != 1 || got[0].ItemID != freeOrphan || got[0].No != 2 {
			t.Fatalf("with busy kind full, started %+v; want free-kind orphan %s attempt 2", got, freeOrphan)
		}
		release()
		synctest.Wait()
		if s := e.items.item(freeOrphan); s.State != domain.Succeeded || s.No != 2 {
			t.Fatalf("free-kind orphan ended at state %v attempt %d, want Succeeded attempt 2", s.State, s.No)
		}
	})
}

func TestOrphanReadFailureRetriesWithoutAnotherResync(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = OrphanBatchSize + 1
		gate := make(chan struct{})
		release := sync.OnceFunc(func() { close(gate) })
		defer release()
		armed := make(chan struct{})
		started := make(chan AttemptInput, count)
		var e *env
		var once sync.Once
		handler := handlerFunc(func(_ context.Context, in AttemptInput) domain.Outcome {
			once.Do(func() {
				e.items.failNext("Orphans", errors.New("transient orphan read failure"))
				close(armed)
			})
			started <- in
			<-gate
			return domain.Outcome{Kind: domain.OutcomeSucceeded}
		})
		e = newEnv(t, handler, count)
		ids := make([]domain.ItemID, 0, count)
		for range count {
			id := e.enqueue(t, "")
			e.orphan(t, id)
			ids = append(ids, id)
		}
		wrapped := &gatedOrphanItems{Items: e.items, armed: armed}
		l := e.loop(e.process("h1"))
		l.Items = wrapped
		runClaimLoop(t, l)
		synctest.Wait()
		e.hints.resync()
		synctest.Wait()
		if got := len(drainAttemptStarts(started)); got != OrphanBatchSize {
			t.Fatalf("before the scheduled retry, started %d handlers, want the first %d-item page", got, OrphanBatchSize)
		}

		e.idle(250 * time.Millisecond)
		synctest.Wait()
		got := drainAttemptStarts(started)
		if len(got) != 1 || got[0].No != 2 {
			t.Fatalf("after a transient second-page read failure, retry started %+v; want the remaining orphan without another Resync", got)
		}
		seen := map[domain.ItemID]bool{got[0].ItemID: true}
		for _, id := range ids {
			if s := e.items.item(id); s.No != 2 || s.State != domain.Running {
				t.Errorf("orphan %s ended at state %v attempt %d, want a running second attempt", id, s.State, s.No)
			}
			seen[id] = true
		}
		if len(seen) != count {
			t.Errorf("started item set has %d IDs, want %d", len(seen), count)
		}
		release()
		synctest.Wait()
	})
}

func TestTerminalOrphanPageStillAdvances(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = OrphanBatchSize + 1
		spec := testKindSpec()
		spec.MaxAttempts = 1
		e := newKindsEnv(t, noop, KindReg{Name: "k", Spec: spec, MaxConcurrent: 1})
		ids := make([]domain.ItemID, 0, count)
		for range count {
			id := e.enqueue(t, "")
			e.orphan(t, id)
			// Spend the last retry while keeping the item orphaned, so the
			// recovery takeover itself returns ErrTerminal.
			ctx := context.WithValue(context.Background(), holderKey{}, domain.HolderID("h1"))
			if _, err := e.items.Acquire(ctx, id, e.clock.Now(), spec); err != nil {
				t.Fatalf("prepare terminal orphan %s: %v", id, err)
			}
			fence := e.items.fence(id)
			e.items.mu.Lock()
			e.items.leases[fence].held = false
			e.items.orphanOf = "h1"
			e.items.mu.Unlock()
			ids = append(ids, id)
		}
		runLoop(t, e, e.process("h1"))
		synctest.Wait()
		e.hints.resync()
		synctest.Wait()
		for _, id := range ids {
			if s := e.items.item(id); s.State != domain.Dead {
				t.Errorf("orphan %s ended at state %v, want Dead after its terminal takeover", id, s.State)
			}
		}
	})
}

func TestFullHeldOrphanPageDoesNotSpin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const count = OrphanBatchSize + 1
		e := newEnv(t, noop, count)
		ids := make([]domain.ItemID, 0, count)
		for range count {
			id := e.enqueue(t, "")
			e.orphan(t, id)
			ids = append(ids, id)
		}
		e.items.mu.Lock()
		for _, id := range ids {
			it := e.items.items[id]
			a, _ := it.Attempt()
			e.items.leases[it.FenceKey()] = &fakeLease{holder: "peer", gen: a.Lease.Gen, held: true}
		}
		e.items.mu.Unlock()

		wrapped := &singleOrphanReadItems{Items: e.items}
		l := e.loop(e.process("h1"))
		l.Items = wrapped
		runClaimLoop(t, l)
		synctest.Wait()
		e.hints.resync()
		synctest.Wait()
		e.idle(time.Minute)
		if got := wrapped.reads(); got != 1 {
			t.Fatalf("a full page whose leases were all held caused %d orphan reads without a new Hint", got)
		}
	})
}

func drainAttemptStarts(ch <-chan AttemptInput) []AttemptInput {
	var out []AttemptInput
	for {
		select {
		case in := <-ch:
			out = append(out, in)
		default:
			return out
		}
	}
}

func runClaimLoop(t *testing.T, l ClaimLoop) (stop func(), done <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	d := make(chan struct{})
	go func() { defer close(d); l.Run(ctx) }()
	t.Cleanup(func() { cancel(); <-d })
	return cancel, d
}

func newKindsEnv(t *testing.T, h Handler, regs ...KindReg) *env {
	t.Helper()
	e := &env{clock: logicalclock.New(testStart), kinds: NewRegistry(), hints: newFakeHints()}
	for _, reg := range regs {
		reg.Handler = h
		if err := e.kinds.Register(reg); err != nil {
			t.Fatal(err)
		}
	}
	e.items = newFakeItems(e.kinds.Spec, e.clock)
	return e
}

func enqueueKind(t *testing.T, e *env, kind domain.KindName) domain.ItemID {
	t.Helper()
	id, _, err := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: kind, Payload: []byte("p")})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type orderedOrphanItems struct {
	Items
	fake       *fakeItems
	prioritize []domain.ItemID
}

func (o *orderedOrphanItems) Orphans(_ context.Context, kinds []domain.KindName, active []domain.ItemID) (OrphanBatch, error) {
	o.fake.mu.Lock()
	defer o.fake.mu.Unlock()
	activeSet := make(map[domain.ItemID]struct{}, len(active))
	for _, id := range active {
		activeSet[id] = struct{}{}
	}
	priority := make(map[domain.ItemID]int, len(o.prioritize))
	for i, id := range o.prioritize {
		priority[id] = i
	}
	type row struct {
		view  domain.ClaimableView
		rank  int
		idKey string
	}
	rows := make([]row, 0)
	for id, it := range o.fake.items {
		attempt, running := it.Attempt()
		if !running || attempt.Holder != o.fake.orphanOf || !containsKind(kinds, it.Kind()) {
			continue
		}
		if _, skip := activeSet[id]; skip {
			continue
		}
		rank, ok := priority[id]
		if !ok {
			rank = len(priority)
		}
		rows = append(rows, row{
			view: domain.ClaimableView{ID: id, Kind: it.Kind(), State: domain.Running, FenceKey: it.FenceKey()},
			rank: rank, idKey: string(id),
		})
	}
	sort.Slice(rows, func(i, j int) bool {
		if rows[i].rank != rows[j].rank {
			return rows[i].rank < rows[j].rank
		}
		return rows[i].idKey < rows[j].idKey
	})
	batch := OrphanBatch{}
	if len(rows) > OrphanBatchSize {
		batch.More = true
		rows = rows[:OrphanBatchSize]
	}
	batch.Items = make([]domain.ClaimableView, 0, len(rows))
	for _, row := range rows {
		batch.Items = append(batch.Items, row.view)
	}
	return batch, nil
}

type gatedOrphanItems struct {
	Items
	armed <-chan struct{}
	mu    sync.Mutex
	calls int
}

func (g *gatedOrphanItems) Orphans(ctx context.Context, kinds []domain.KindName, active []domain.ItemID) (OrphanBatch, error) {
	g.mu.Lock()
	g.calls++
	call := g.calls
	g.mu.Unlock()
	if call == 2 {
		select {
		case <-g.armed:
		case <-ctx.Done():
			return OrphanBatch{}, ctx.Err()
		}
	}
	return g.Items.Orphans(ctx, kinds, active)
}

type singleOrphanReadItems struct {
	Items
	mu    sync.Mutex
	calls int
}

func (s *singleOrphanReadItems) Orphans(ctx context.Context, kinds []domain.KindName, active []domain.ItemID) (OrphanBatch, error) {
	s.mu.Lock()
	s.calls++
	call := s.calls
	s.mu.Unlock()
	if call > 1 {
		<-ctx.Done()
		return OrphanBatch{}, ctx.Err()
	}
	return s.Items.Orphans(ctx, kinds, active)
}

func (s *singleOrphanReadItems) reads() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.calls
}
