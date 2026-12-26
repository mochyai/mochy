package app

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
)

// DB implements store.DB except Isolate, which the provider adds by
// embedding *DB.
type DB struct {
	engine  Engine
	bus     HintBus
	leases  LeaseRepo
	logs    LogRepo
	cfg     Config
	proc    *process
	ahead   []store.SchemaAhead
	metrics atomic.Pointer[obs.Metrics]
	tracer  atomic.Pointer[obs.Tracer]
}

// redoBase is the first redo backoff, as the old Finish loop had it
// (910e189 internal/biz/task/core.go).
const redoBase = 20 * time.Millisecond

var errAlreadyCommitted = errors.New("store: previous attempt already committed")

// InTx runs fn in one engine transaction bounded by the earlier of the ctx
// deadline and MaxTxDuration, and redoes it by the store.DB rule: always
// after a failure known not to have committed, after ErrCommitUnknown only
// under Fenced. A commit whose outcome was unknown may have landed without
// its Hints: every exit after ErrCommitUnknown sends every process a Resync.
func (d *DB) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error {
	start := time.Now()
	outcome := "error"
	var span *obs.Span
	if obs.SpanContextOf(ctx).Valid() {
		ctx, span = d.tracer.Load().Start(ctx, "store.tx", obs.SpanKindInternal,
			obs.String("mochy.store.engine", string(d.engine.Engine())))
	}
	var redos int64
	var txErr error
	defer func() {
		d.metrics.Load().ObserveStoreOp("tx", outcome, time.Since(start))
		finishStoreTxSpan(span, outcome, redos, txErr)
	}()
	var engineErr bool
	engineErr, txErr = d.inTx(ctx, start, &redos, fn, opts...)
	outcome = storeOpOutcome(txErr, engineErr)
	return txErr
}

func (d *DB) inTx(ctx context.Context, start time.Time, redos *int64, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) (bool, error) {
	if marked(ctx) {
		return false, store.ErrNestedTx
	}
	fences := store.FencesOf(opts)
	exclusive := store.FencedExclusive(opts)
	confirm := slices.Contains(opts, store.ConfirmCommit())
	fenced := len(fences) > 0
	backoff := redoBase
	budget, ceil := d.cfg.LivenessTTL*2/3, max(d.cfg.LivenessTTL/6, redoBase)
	unknown, halt := false, d.proc.halt()
	var prev *tx
	defer func() {
		if prev != nil {
			close(prev.done)
		}
		if unknown {
			d.resyncAll()
		}
	}()
	for {
		redo, engineErr, err := d.attempt(ctx, fn, fences, exclusive, confirm, &prev)
		if errors.Is(err, store.ErrCommitUnknown) {
			unknown = true
			if !fenced {
				return engineErr, err
			}
		}
		if err == nil || !redo {
			return engineErr, err
		}
		if time.Since(start)+backoff > budget {
			return engineErr, err
		}
		slog.Warn("store: redoing transaction", "err", err, "backoff", backoff)
		select {
		case <-ctx.Done():
			return engineErr, err
		case <-halt:
			return engineErr, err
		case <-time.After(backoff):
		}
		*redos++
		d.metrics.Load().IncStoreTxRedo()
		backoff = min(2*backoff, ceil)
	}
}

// attempt runs fn once. redo reports an error the redo rule may repeat:
// ErrRetryable from the store itself, or ErrCommitUnknown from COMMIT. An
// error fn made up itself, or the Tx deadline, is never redone. prev holds
// a fenced Tx whose COMMIT returned ErrCommitUnknown: once openFences
// verifies every declared Gen unchanged, alreadyCommitted checks whether
// prev's fenced append landed and, if so, finishes prev instead of running fn.
func (d *DB) attempt(ctx context.Context, fn func(context.Context, store.Tx) error, fences []kernel.LeaseRef, exclusive, confirm bool, prev **tx) (redo bool, engineErr bool, err error) {
	tctx, cancel := context.WithTimeout(ctx, d.cfg.MaxTxDuration)
	defer cancel()
	tctx = context.WithValue(tctx, txMark{}, true)
	// The driver uses Begin's context for COMMIT too. Keep the original
	// context for fn, rollback checks and retries. Only the driver's
	// cancellation link is cut when this attempt is ready to commit.
	engineCtx := tctx
	var stopCancel func() bool
	if confirm {
		if err := tctx.Err(); err != nil {
			return false, false, err
		}
		deadline, _ := tctx.Deadline()
		var cancelEngine context.CancelFunc
		engineCtx, cancelEngine = context.WithDeadline(context.WithoutCancel(tctx), deadline)
		defer cancelEngine()
		stopCancel = context.AfterFunc(tctx, cancelEngine)
		defer stopCancel()
	}
	etx, err := d.engine.Begin(engineCtx)
	if err != nil {
		return errors.Is(err, store.ErrRetryable) && ctx.Err() == nil, true, err
	}
	t := &tx{ctx: tctx, engine: d.engine.Engine(), etx: etx, done: make(chan struct{})}
	keepOpen := false
	defer func() {
		if !keepOpen {
			close(t.done)
		}
	}()
	if err := runTx(tctx, t, func(c context.Context, st store.Tx) error {
		if err := d.openFences(t, fences, exclusive, *prev); err != nil {
			return err
		}
		ok, err := d.alreadyCommitted(t, *prev)
		if err != nil {
			return err
		}
		if ok {
			return errAlreadyCommitted
		}
		if *prev != nil {
			close((*prev).done)
			*prev = nil
		}
		err = fn(c, st)
		if confirm && err == nil {
			// Disarm before runTx's final tctx.Err check. If cancellation
			// already won, runTx rolls back instead of sending COMMIT.
			stopCancel()
		}
		return err
	}); errors.Is(err, errAlreadyCommitted) {
		p := *prev
		*prev = nil
		d.afterCommit(p)
		close(p.done)
		return false, false, nil
	} else if err != nil {
		return t.retryable() && ctx.Err() == nil, t.aborted != nil, err
	}
	if err := etx.Commit(); err != nil {
		redo = (errors.Is(err, store.ErrRetryable) || errors.Is(err, store.ErrCommitUnknown)) && ctx.Err() == nil
		if redo && len(fences) > 0 && errors.Is(err, store.ErrCommitUnknown) {
			*prev = t
			keepOpen = true
		}
		return redo, true, err
	}
	d.afterCommit(t)
	return false, false, nil
}

// alreadyCommitted checks, after openFences verified every declared Gen
// unchanged, whether prev committed: either prev released a declared
// fenced key whose row is now unheld at the same Gen, or prev's fenced
// append advanced its stream head.
func (d *DB) alreadyCommitted(t *tx, prev *tx) (bool, error) {
	if prev == nil {
		return false, nil
	}
	for k := range prev.released {
		if !t.declared[k] {
			continue
		}
		if r, ok := t.fences[k]; ok && r.s.Holder == "" {
			return true, nil
		}
	}
	if prev.fencedWrite == nil {
		return false, nil
	}
	w := prev.fencedWrite
	heads, err := d.logs.Heads(t, w.table, []string{w.key})
	if err != nil {
		return false, err
	}
	return heads[w.key].Head > w.from, nil
}

// openFences reads the declared keys' rows in one statement (FOR SHARE, or
// FOR NO KEY UPDATE when exclusive is set) and puts them into the fence set;
// a moved Gen or an already-released key is ErrLeaseLost before fn runs,
// unless prev is an ErrCommitUnknown attempt that itself released that key so
// alreadyCommitted can recognize its own commit.
func (d *DB) openFences(t *tx, refs []kernel.LeaseRef, exclusive bool, prev *tx) error {
	if len(refs) == 0 {
		return nil
	}
	t.declared = make(map[string]bool, len(refs))
	keys := make([]string, 0, len(refs))
	for _, r := range refs {
		if !t.declared[r.Key] {
			keys = append(keys, r.Key)
		}
		t.declared[r.Key] = true
	}
	slices.Sort(keys)
	var (
		rows map[string]domain.LeaseState
		err  error
	)
	if exclusive {
		rows, err = d.leases.Lock(t, keys)
	} else {
		rows, err = d.leases.Share(t, keys)
	}
	if err != nil {
		return err
	}
	var released bool
	for _, r := range refs {
		s, ok := rows[r.Key]
		if !ok || s.Gen != r.Gen {
			return store.ErrLeaseLost
		}
		if s.Holder == "" && (prev == nil || !prev.released[r.Key]) {
			released = true
		}
	}
	if released {
		return store.ErrLeaseReleased
	}
	for _, s := range rows {
		t.join(s, true)
	}
	return nil
}

// runTx runs fn and rolls back on an error, an aborted Tx, an ended ctx or
// a panic, which it re-raises.
func runTx(ctx context.Context, t *tx, fn func(context.Context, store.Tx) error) error {
	defer func() {
		if p := recover(); p != nil {
			_ = t.etx.Rollback()
			panic(p)
		}
	}()
	err := fn(ctx, t)
	if err == nil {
		err = t.ready()
	}
	if err != nil {
		_ = t.etx.Rollback()
	}
	return err
}

// afterCommit publishes the coalesced Hints and runs the callbacks in
// registration order. A panicking callback is logged and skipped: the
// commit already stands.
// resyncAll sends a Resync to every subscriber of every process: the Hints
// of a commit that may have landed unseen are lost, which is the lost-Hint
// case a Resync repairs (D-r2-8).
func (d *DB) resyncAll() { d.bus.Publish([]store.Hint{{Topic: store.ResyncTopic}}) }

func (d *DB) afterCommit(t *tx) {
	// Publish checked every payload, so coalescing cannot fail here.
	if hs, _ := domain.CoalesceHints(t.hints); len(hs) > 0 {
		d.bus.Publish(hs)
	}
	for _, fn := range t.onCommit {
		runCallback(fn)
	}
}

func runCallback(fn func()) {
	defer func() {
		if p := recover(); p != nil {
			slog.Error("store: OnCommit callback panicked", "panic", p)
		}
	}()
	fn()
}

// Read gives fn one read-only snapshot bounded like InTx by the earlier
// of the ctx deadline and MaxTxDuration, always rolled back afterwards.
// The bound covers the wait for a pooled connection too, so a read that
// cannot get one ends instead of waiting for ever.
func (d *DB) Read(ctx context.Context, fn func(ctx context.Context, s store.Snapshot) error) error {
	start := time.Now()
	outcome := "error"
	var span *obs.Span
	if obs.SpanContextOf(ctx).Valid() {
		ctx, span = d.tracer.Load().Start(ctx, "store.read", obs.SpanKindInternal,
			obs.String("mochy.store.engine", string(d.engine.Engine())))
	}
	var readErr error
	defer func() {
		d.metrics.Load().ObserveStoreOp("read", outcome, time.Since(start))
		finishStoreReadSpan(span, outcome, readErr)
	}()
	var engineErr bool
	readErr, engineErr = d.read(ctx, fn)
	outcome = storeOpOutcome(readErr, engineErr)
	return readErr
}

func (d *DB) read(ctx context.Context, fn func(ctx context.Context, s store.Snapshot) error) (error, bool) {
	if marked(ctx) {
		return store.ErrNestedTx, false
	}
	ctx, cancel := context.WithTimeout(ctx, d.cfg.MaxTxDuration)
	defer cancel()
	ctx = context.WithValue(ctx, txMark{}, true)
	etx, err := d.engine.BeginRead(ctx)
	if err != nil {
		return err, true
	}
	defer func() { _ = etx.Rollback() }()
	t := &tx{ctx: ctx, engine: d.engine.Engine(), etx: etx}
	err = fn(ctx, t)
	return err, t.aborted != nil
}

func (d *DB) Engine() store.Engine   { return d.engine.Engine() }
func (d *DB) Leases() store.Leases   { return leases{d.leases, d.proc} }
func (d *DB) Process() store.Process { return d.proc }
func (d *DB) Logs() store.Logs       { return logs{d.logs} }
func (d *DB) Hints() store.Hints     { return hints{d.bus} }

func (d *DB) SchemaAhead() []store.SchemaAhead { return d.ahead }

// Close stops the renewal timer, then the Hint bus, then the engine they
// may send through. The liveness row is left to expire, as after a crash.
func (d *DB) Close() error {
	d.proc.close()
	return errors.Join(d.bus.Close(), d.engine.Close())
}
