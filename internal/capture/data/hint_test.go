package data_test

import (
	"context"
	capturedata "github.com/mochyai/mochy/internal/capture/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"testing"
	"time"
)

// heard collects the pref hints delivered before a marker published now:
// hints reach a subscriber in commit order, so every hint of an earlier
// commit is in the result, and a change that published nothing is absent.
func heard(t *testing.T, db store.DB, ch <-chan store.Hint) []kernel.PrefHint {
	t.Helper()
	var got []kernel.PrefHint
	for _, h := range storetest.AwaitMarker(t, db, ch, kernel.PrefTopic) {
		if h.Topic != kernel.PrefTopic {
			continue
		}
		p, err := kernel.DecodePrefHint(h.Payload)
		if err != nil {
			t.Fatalf("hint payload %q: %v", h.Payload, err)
		}
		got = append(got, p)
	}
	return got
}

// rejectPeriods makes every period insert fail until the returned func
// lifts it, the CHECK(false) of old TestPreferencesPatchPublishesWithItsCommit.
func rejectPeriods(t *testing.T, db store.DB) func() {
	t.Helper()
	add := query.Pick(db.Engine(),
		`ALTER TABLE capture_consent_periods ADD CONSTRAINT reject_period CHECK (false) NOT VALID`,
		`CREATE TRIGGER reject_period BEFORE INSERT ON capture_consent_periods BEGIN SELECT RAISE(ABORT, 'rejected'); END`)
	drop := query.Pick(db.Engine(),
		`ALTER TABLE capture_consent_periods DROP CONSTRAINT reject_period`,
		`DROP TRIGGER reject_period`)
	exec := func(q string) error {
		return db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
			_, err := query.Of(tx).Exec(q)
			return err
		})
	}
	must(t, "add reject", exec(add))
	return func() { must(t, "drop reject", exec(drop)) }
}

// Row 54: a refused period insert rolls back the whole Set and is never
// heard; the later success is heard once, for its owner, on capture's topic.
func testFailedInsertPublishesNothing(t *testing.T, db store.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, repo := newConsent(db)
	alice := newOwner()
	ch := storetest.Subscribe(t, ctx, db, kernel.PrefTopic)

	lift := rejectPeriods(t, db)
	if _, err := c.Set(ctx, kernel.Principal{Owner: alice}, true); err == nil {
		t.Fatal("Set succeeded although the period insert was refused")
	}
	lift()
	if _, v, err := repo.Get(ctx, alice); err != nil || v != 0 {
		t.Fatalf("rolled-back Set left v%d %v; want v0", v, err)
	}
	set(t, c, alice, true)
	got := heard(t, db, ch)
	if len(got) != 1 || got[0] != (kernel.PrefHint{Owner: alice, Topic: capturedata.HintTopic}) {
		t.Fatalf("heard %+v; want exactly one {%s %s}", got, alice, capturedata.HintTopic)
	}
	if l, _, err := repo.Get(ctx, alice); err != nil {
		t.Fatal(err)
	} else if on, _ := l.On(); !on {
		t.Fatal("hint heard but the ledger is not opted in")
	}
}

// A set to the current value writes nothing and publishes nothing.
func testUnchangedSetWritesNothing(t *testing.T, db store.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, repo := newConsent(db)
	o := newOwner()
	set(t, c, o, true)
	ch := storetest.Subscribe(t, ctx, db, kernel.PrefTopic)
	set(t, c, o, true)
	if got := heard(t, db, ch); len(got) != 0 {
		t.Fatalf("unchanged set published %+v", got)
	}
	if _, v, err := repo.Get(ctx, o); err != nil || v != 1 {
		t.Fatalf("unchanged set moved the version: v%d %v; want v1", v, err)
	}
}

// PrefHints yields owners of capture's hints and skips other owners'
// topics, so another context's switch never invalidates the consent cache.
func testPrefHintsYieldCaptureOwners(t *testing.T, db store.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	hints := capturedata.NewPrefHints(db)
	captured, other := newOwner(), newOwner()
	// Errors are ignored: the loop ends with ctx, which fails its last InTx.
	publish := func(o kernel.OwnerID, topic string) {
		b, _ := kernel.PrefHint{Owner: o, Topic: topic}.Encode()
		_ = db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			return db.Hints().Publish(tx, kernel.PrefTopic, b)
		})
	}
	done := make(chan struct{})
	defer func() { cancel(); <-done }()
	go func() {
		defer close(done)
		// The subscription goes live asynchronously; keep publishing until
		// the consumer has seen capture's hint.
		for ctx.Err() == nil {
			publish(other, "memory")
			publish(captured, capturedata.HintTopic)
			time.Sleep(50 * time.Millisecond)
		}
	}()
	for o := range hints.Subscribe(ctx) {
		if o == "" {
			continue // a resync
		}
		if o != captured {
			t.Fatalf("yielded %s; only capture's owner %s was expected", o, captured)
		}
		cancel()
		return
	}
	t.Fatal("PrefHints ended without yielding")
}
