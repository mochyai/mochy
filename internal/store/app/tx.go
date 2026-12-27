package app

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

type txMark struct{}

func marked(ctx context.Context) bool { return ctx.Value(txMark{}) != nil }

// tx wraps one EngineTx for InTx and Read; it is the handle the store
// hands out and its query surface. The first SQL or hard error aborts it
// and every later statement returns ErrTxAborted, on both engines;
// ErrNotFound from QueryRow is soft and leaves it usable.
type tx struct {
	store.TxSeal
	ctx      context.Context
	engine   store.Engine
	etx      EngineTx
	done     chan struct{} // Done; nil on a Read or a process Tx
	aborted  error
	onCommit []func()
	hints    []store.Hint
	// fences is the Tx's fence set (D-r3-4): the key rows declared by
	// Fenced, Acquired or Checked in this Tx, as this Tx last saw or wrote
	// them. A row read FOR SHARE cannot move under the Tx, so the set is
	// current until commit.
	fences map[string]fenceRow
	// declared are the keys of the Fenced refs; released records keys this
	// Tx released via Leases.Release; fencedWrite records the first stream
	// head this Tx advanced under a declared fence, so a retry after
	// ErrCommitUnknown can check whether this Tx landed before closing Done
	// or running fn again.
	declared    map[string]bool
	released    map[string]bool
	fencedWrite *fencedHead
}

type fencedHead struct {
	table string
	key   string
	from  kernel.Seq
}

// retryable reports that the Tx failed by an error known not to have
// committed: the first hard error wraps ErrRetryable and the Tx deadline
// did not cause it.
func (t *tx) retryable() bool {
	return t.aborted != nil && errors.Is(t.aborted, store.ErrRetryable) && t.ctx.Err() == nil
}

// fenceRow is a key row of the fence set. own records that a ref of this
// Tx matched it (declared, Acquired, or Checked without loss); a row read
// for a stale ref is kept only so the key is not read again.
type fenceRow struct {
	s   domain.LeaseState
	own bool
}

// fence returns key's row in the fence set, nil when it is not in it.
func (t *tx) fence(key string) *domain.Lease {
	r, ok := t.fences[key]
	if !ok {
		return nil
	}
	return domain.RestoreLease(r.s)
}

// fenceSet returns, for the fenced streams in heads whose key is in the
// fence set, the row an append is judged by: the row itself when this Tx
// owns a ref of it, else an unheld row, since a stale ref guards nothing.
func (t *tx) fenceSet(heads map[string]domain.StreamState) map[string]*domain.Lease {
	var out map[string]*domain.Lease
	for _, h := range heads {
		r, ok := t.fences[h.FenceKey]
		if h.FenceKey == "" || !ok {
			continue
		}
		if out == nil {
			out = make(map[string]*domain.Lease, len(heads))
		}
		if r.own {
			out[h.FenceKey] = domain.RestoreLease(r.s)
		} else {
			out[h.FenceKey] = domain.NewLease(h.FenceKey)
		}
	}
	return out
}

// join puts key's row as this Tx read or wrote it into the fence set; own
// once set stays set.
func (t *tx) join(s domain.LeaseState, own bool) {
	if t.fences == nil {
		t.fences = make(map[string]fenceRow, 2)
	}
	t.fences[s.Key] = fenceRow{s: s, own: own || t.fences[s.Key].own}
}

// txOf recovers the Tx InTx handed out. store.Tx is sealed, so another
// implementation is a programming error.
func txOf(t store.Tx) *tx {
	x, ok := t.(*tx)
	if !ok {
		panic(fmt.Sprintf("store/app: Tx of type %T was not created by InTx", t))
	}
	return x
}

// abort records the first hard error; later errors keep the first cause.
func (t *tx) abort(err error) error {
	if t.aborted == nil {
		t.aborted = fmt.Errorf("%w: %w", store.ErrTxAborted, err)
	}
	return err
}

// ready rejects statements on an aborted Tx or one whose ctx has ended.
func (t *tx) ready() error {
	if t.aborted != nil {
		return t.aborted
	}
	if err := t.ctx.Err(); err != nil {
		t.abort(err)
		return t.aborted
	}
	return nil
}

// check aborts the Tx on any error but the soft ErrNotFound.
func (t *tx) check(err error) error {
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		t.abort(err)
	}
	return err
}

// ownedFences returns the sorted fence keys currently held and owned by
// this Tx, matching domain.CheckFence's acceptance rule (own && holder != "").
func (t *tx) ownedFences() []string {
	if len(t.fences) == 0 {
		return nil
	}
	var out []string
	for k, r := range t.fences {
		if r.own && r.s.Holder != "" {
			out = append(out, k)
		}
	}
	if len(out) > 1 {
		slices.Sort(out)
	}
	return out
}

func (t *tx) Engine() store.Engine { return t.engine }

func (t *tx) Exec(sql string, args ...any) (query.Result, error) {
	if err := t.ready(); err != nil {
		return nil, err
	}
	r, err := t.etx.Exec(sql, args...)
	return r, t.check(err)
}

func (t *tx) Query(sql string, args ...any) (query.Rows, error) {
	if err := t.ready(); err != nil {
		return nil, err
	}
	rs, err := t.etx.Query(sql, args...)
	if err != nil {
		return nil, t.check(err)
	}
	return rows{rs, t}, nil
}

func (t *tx) QueryRow(sql string, args ...any) query.Row {
	if err := t.ready(); err != nil {
		return errRow{err}
	}
	return row{t.etx.QueryRow(sql, args...), t}
}

func (t *tx) OnCommit(fn func()) { t.onCommit = append(t.onCommit, fn) }

// Done is closed when attempt returns, after afterCommit. Not the run's
// ctx: a cancel ends that while COMMIT may still land.
func (t *tx) Done() <-chan struct{} { return t.done }

type rows struct {
	query.Rows
	t *tx
}

func (r rows) Scan(dest ...any) error { return r.t.check(r.Rows.Scan(dest...)) }
func (r rows) Err() error             { return r.t.check(r.Rows.Err()) }

type row struct {
	query.Row
	t *tx
}

func (r row) Scan(dest ...any) error { return r.t.check(r.Row.Scan(dest...)) }

type errRow struct{ err error }

func (r errRow) Scan(...any) error { return r.err }
