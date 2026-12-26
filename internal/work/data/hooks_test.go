package data_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

func assertPanics(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if r := recover(); r == nil {
			t.Fatalf("%s: expected panic, got none", name)
		}
	}()
	fn()
}

func TestStoreHookRegistrationValidationAndSeal(t *testing.T) {
	t.Parallel()
	noopEnd := func(context.Context, store.Tx, domain.AttemptEnded, kernel.LeaseRef) error { return nil }
	noopTerm := func(context.Context, store.Tx, domain.Item, domain.ItemTerminated, kernel.LeaseRef) error { return nil }

	ownSeed := map[domain.KindName]app.AttemptEndHook{"k.own": noopEnd}
	termSeed := map[domain.KindName]app.TerminalHook{"k.term": noopTerm}
	hooksSeed := []app.AttemptEndHook{noopEnd}
	s := workdata.New(nil, workdata.Options{Hooks: hooksSeed, Own: ownSeed, Terminal: termSeed})

	// Mutating caller-owned slice/maps after New must not affect store state.
	ownSeed["k.extra"] = noopEnd
	termSeed["k.extra"] = noopTerm
	hooksSeed[0] = nil

	// Validation on nil/empty/duplicate (including constructor-seeded kinds).
	assertPanics(t, "nil attempt-end hook", func() { s.RegisterAttemptEnd(noopEnd, nil) })
	assertPanics(t, "empty own kind", func() { s.RegisterOwnAttemptEnd("", noopEnd) })
	assertPanics(t, "nil own hook", func() { s.RegisterOwnAttemptEnd("k.new", nil) })
	assertPanics(t, "duplicate seeded own kind", func() { s.RegisterOwnAttemptEnd("k.own", noopEnd) })
	assertPanics(t, "empty terminal kind", func() { s.RegisterTerminal("", noopTerm) })
	assertPanics(t, "nil terminal hook", func() { s.RegisterTerminal("k.new", nil) })
	assertPanics(t, "duplicate seeded terminal kind", func() { s.RegisterTerminal("k.term", noopTerm) })

	// Extra keys added to caller map after New were not observed by Store.
	s.RegisterOwnAttemptEnd("k.extra", noopEnd)
	s.RegisterTerminal("k.extra", noopTerm)

	// Duplicate registration after Register* panics.
	assertPanics(t, "duplicate registered own kind", func() { s.RegisterOwnAttemptEnd("k.extra", noopEnd) })
	assertPanics(t, "duplicate registered terminal kind", func() { s.RegisterTerminal("k.extra", noopTerm) })

	// Seal is idempotent and blocks subsequent registrations.
	s.Seal()
	s.Seal()
	assertPanics(t, "RegisterAttemptEnd after Seal", func() { s.RegisterAttemptEnd(noopEnd) })
	assertPanics(t, "RegisterOwnAttemptEnd after Seal", func() { s.RegisterOwnAttemptEnd("k.after", noopEnd) })
	assertPanics(t, "RegisterTerminal after Seal", func() { s.RegisterTerminal("k.after", noopTerm) })
}

func TestStoreRegisteredHooksDispatchOrderAndLazySeal(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := context.Background()
		spec := domain.KindSpec{
			MaxAttempts: 1,
			Timeout:     time.Minute,
			Retention:   time.Hour,
			Backoff:     domain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
			FenceKey:    func(id domain.ItemID, _ []byte) string { return "item:" + string(id) },
		}
		kinds := func(domain.KindName) (domain.KindSpec, error) { return spec, nil }

		var trace []string
		s := workdata.New(db, workdata.Options{Kinds: kinds})
		s.RegisterAttemptEnd(
			func(context.Context, store.Tx, domain.AttemptEnded, kernel.LeaseRef) error {
				trace = append(trace, "end-1")
				return nil
			},
			func(context.Context, store.Tx, domain.AttemptEnded, kernel.LeaseRef) error {
				trace = append(trace, "end-2")
				return nil
			},
		)
		s.RegisterTerminal("k.normal", func(context.Context, store.Tx, domain.Item, domain.ItemTerminated, kernel.LeaseRef) error {
			trace = append(trace, "term-normal")
			return nil
		})
		s.RegisterOwnAttemptEnd("k.owned", func(context.Context, store.Tx, domain.AttemptEnded, kernel.LeaseRef) error {
			trace = append(trace, "own")
			return nil
		})

		now := time.Now().UTC()
		var id domain.ItemID
		err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			id, _, err = s.EnqueueTx(ctx, tx, app.EnqueueReq{Kind: "k.normal", Payload: []byte("{}"), Due: now}, app.NewItemID(), now)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		// EnqueueTx triggers apply -> lazy Seal, so post-use Register* must fail fast.
		assertPanics(t, "RegisterTerminal after lazy seal", func() {
			s.RegisterTerminal("k.late", func(context.Context, store.Tx, domain.Item, domain.ItemTerminated, kernel.LeaseRef) error { return nil })
		})

		held, done := db.Process().Hold(ctx, "item:"+string(id))
		in, err := s.Acquire(held, id, now, spec)
		done()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.End(ctx, in.No, in.Lease, domain.Outcome{Kind: domain.OutcomeFailed}, now, spec); err != nil {
			t.Fatal(err)
		}
		want := []string{"end-1", "end-2", "term-normal"}
		if !slices.Equal(trace, want) {
			t.Fatalf("hook trace = %v, want %v", trace, want)
		}
	})
}
