package loop_test

import (
	"context"
	"sync"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/store"
)

// txHook is the store the loop's writes go through, with fn called before
// every Tx the loop opens (each write is one Tx): n counts them from 1, so
// n == 1 is the attempt's OpenStream. A non-nil error from fn fails that
// Tx before it runs, as a write the store refused.
type txHook struct {
	store.Transactor
	mu sync.Mutex
	n  int
	fn func(n int) error
}

func hookTx(fn func(n int) error) func(store.Transactor) store.Transactor {
	return func(tx store.Transactor) store.Transactor { return &txHook{Transactor: tx, fn: fn} }
}

func (h *txHook) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error {
	h.mu.Lock()
	h.n++
	n := h.n
	h.mu.Unlock()
	if err := h.fn(n); err != nil {
		return err
	}
	return h.Transactor.InTx(ctx, fn, opts...)
}

// stopRoot records a user stop of rx1 through another process's
// execution service, as a stop landing on a peer does: the root execution
// row is stopping, which the holder's next write reads.
func (m *mem) stopRoot() {
	m.t.Helper()
	if _, err := newFx(m.t, m.d.DB).Exec.Cancel(m.t.Context(), execapp.CancelCmd{Owner: "o1", ID: "rx1", Reason: execdomain.UserStop}); err != nil {
		m.t.Fatal(err)
	}
}
