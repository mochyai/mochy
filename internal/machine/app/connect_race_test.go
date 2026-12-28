package app_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

type afterMachineRead struct {
	app.Tx
	after func()
}

func (tx afterMachineRead) GetMachine(ctx context.Context, id kernel.MachineID) (*domain.Machine, int64, error) {
	m, version, err := tx.Tx.GetMachine(ctx, id)
	if err == nil {
		tx.after()
	}
	return m, version, err
}

type beforeTx struct {
	store.Transactor
	before func()
}

func (tx beforeTx) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	tx.before()
	return tx.Transactor.InTx(ctx, fn, opts...)
}

func TestConnectRevokeInterleave(t *testing.T) {
	for _, order := range []string{"revoke-wins", "connect-wins"} {
		t.Run(order, func(t *testing.T) {
			matrix.Reopen(t, []store.Migrations{machinesql.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
				w := newSQLWorld(t, open)
				b := w.process("revoker")
				id, key := w.paired(b)
				read, release := make(chan struct{}), make(chan struct{})
				unblock := sync.OnceFunc(func() { close(release) })
				t.Cleanup(unblock)
				pause := sync.OnceFunc(func() { close(read); <-release })
				a := w.service("a", func(cfg *app.Config) {
					if order == "connect-wins" {
						return
					}
					if w.sql.db.Engine() == store.EngineSQLite {
						// SQLite serializes writers before the first read. Its competing
						// connection waits outside the transaction, then sees the revoke.
						cfg.Tx = beforeTx{cfg.Tx, pause}
					} else {
						bind := cfg.Bind
						cfg.Bind = func(tx store.Tx) app.Tx { return afterMachineRead{bind(tx), pause} }
					}
				})
				c := &conn{}
				if order == "revoke-wins" {
					done := make(chan error, 1)
					go func() { _, err := wsConnect(a, c, id, key); done <- err }()
					<-read
					if err := b.RevokeMachine(t.Context(), alice, id); err != nil {
						t.Fatal(err)
					}
					unblock()
					if err := <-done; !errors.Is(err, app.ErrConflict) && !errors.Is(err, domain.ErrMachineRevoked) {
						t.Fatalf("connect after revoke = %v", err)
					}
				} else {
					if _, err := wsConnect(a, c, id, key); err != nil {
						t.Fatal(err)
					}
					if err := b.RevokeMachine(t.Context(), alice, id); err != nil {
						t.Fatal(err)
					}
					if err := a.OnMachineHint(t.Context(), id, 1); err != nil {
						t.Fatal(err)
					}
				}
				if order == "connect-wins" {
					// The daemon drops its key on a revoked close and redials on any
					// other, so the reason is part of the rule.
					if _, _, _, closed := c.snapshot(); closed != app.CloseRevoked {
						t.Fatalf("the holder closed the revoked connection with %v", closed)
					}
				}
				if held := a.Connections().Held(); len(held) != 0 {
					t.Fatalf("revoked connection held: %v", held)
				}
				if h, err := w.sql.read.Holding(t.Context(), id); err != nil || h.Connected() {
					t.Fatalf("holding: %+v %v", h, err)
				}
				if _, err := wsConnect(a, &conn{}, id, key); !errors.Is(err, domain.ErrMachineRevoked) {
					t.Fatalf("reconnect: %v", err)
				}
			})
		})
	}
}

type failedTx struct {
	store.Transactor
	err error
}

func (tx failedTx) InTx(context.Context, func(context.Context, store.Tx) error, ...store.TxOption) error {
	return tx.err
}

func TestFailedRevokeKeepsMachineUsable(t *testing.T) {
	matrix.Reopen(t, []store.Migrations{machinesql.Migrations()}, "", func(t *testing.T, open func(*testing.T) store.DB) {
		w := newSQLWorld(t, open)
		a := w.process("holder")
		id, key := w.paired(a)
		c := &conn{}
		epoch, err := wsConnect(a, c, id, key)
		if err != nil {
			t.Fatal(err)
		}
		fault := errors.New("revoke transaction failed")
		b := w.service("b", func(cfg *app.Config) { cfg.Tx = failedTx{cfg.Tx, fault} })
		if err := b.RevokeMachine(t.Context(), alice, id); !errors.Is(err, fault) {
			t.Fatalf("revoke: %v", err)
		}
		if st, err := a.GetStatus(t.Context(), "alice", id); err != nil || st.Presence != domain.PresenceOnline {
			t.Fatalf("status: %+v %v", st, err)
		}
		result := invokeAsync(a, execReq("after-failed-revoke", id))
		waitSent(t, c, 1)
		if err := a.ReceiveFrame(t.Context(), c, frame(id, epoch, "after-failed-revoke", 1, "usable", completed())); err != nil {
			t.Fatal(err)
		}
		if got := <-result; got.err != nil || got.data != "usable" || got.end == nil || *got.end != domain.Completed() {
			t.Fatalf("call: %+v", got)
		}
	})
}
