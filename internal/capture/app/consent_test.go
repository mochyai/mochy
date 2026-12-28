package app

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// ledgers is an in-memory ConsentStore.
type ledgers struct {
	mu   sync.Mutex
	rows map[kernel.OwnerID]ledgerRow
}

type ledgerRow struct {
	l domain.ConsentLedger
	v Version
}

func newLedgers() *ledgers { return &ledgers{rows: map[kernel.OwnerID]ledgerRow{}} }

func (f *ledgers) Get(_ context.Context, o kernel.OwnerID) (domain.ConsentLedger, Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.rows[o]
	if !ok {
		return domain.NewConsentLedger(o), 0, nil
	}
	return domain.RestoreLedger(r.l.Snapshot()), r.v, nil
}

func (f *ledgers) Save(_ context.Context, l domain.ConsentLedger, expected Version, _ []domain.ConsentEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.rows[l.Owner()].v != expected {
		return ErrVersionConflict
	}
	f.rows[l.Owner()] = ledgerRow{l: l, v: expected + 1}
	return nil
}

func (f *ledgers) GetIn(_ store.Tx, o kernel.OwnerID) (domain.ConsentLedger, Version, error) {
	return f.Get(context.Background(), o)
}

func (f *ledgers) SaveIn(_ store.Tx, l domain.ConsentLedger, expected Version, evs []domain.ConsentEvent) error {
	return f.Save(context.Background(), l, expected, evs)
}

// A switch to the value already in force writes nothing.
func TestConsentSetGet(t *testing.T) {
	f := newLedgers()
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	c := NewConsent(f, logicalclock.New(now))
	p := kernel.Principal{Owner: "o1"}
	ctx := context.Background()
	if v, err := c.Get(ctx, p); err != nil || v.On {
		t.Fatalf("zero consent = %+v, %v", v, err)
	}
	for _, tc := range []struct {
		on   bool
		want ConsentView
	}{{true, ConsentView{true, now}}, {true, ConsentView{true, now}}, {false, ConsentView{}}} {
		got, err := c.Set(ctx, p, tc.on)
		if err != nil || got != tc.want {
			t.Errorf("Set(%v) = %+v, %v, want %+v", tc.on, got, err, tc.want)
		}
	}
	if f.rows["o1"].v != 2 {
		t.Errorf("ledger version %d, want 2: a no-op switch must not write", f.rows["o1"].v)
	}
}
