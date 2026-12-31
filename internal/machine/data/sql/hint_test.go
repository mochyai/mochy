package sql_test

import (
	"context"
	"crypto/ed25519"
	"errors"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/machinetest"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func heardAccountHints(t *testing.T, db store.DB, ch <-chan store.Hint) []kernel.PrefHint {
	t.Helper()
	var got []kernel.PrefHint
	for _, h := range storetest.AwaitMarker(t, db, ch, kernel.PrefTopic) {
		if h.Topic != kernel.PrefTopic {
			continue
		}
		ph, err := kernel.DecodePrefHint(h.Payload)
		if err != nil {
			t.Fatalf("decode PrefHint %q: %v", h.Payload, err)
		}
		got = append(got, ph)
	}
	return got
}

func wantAccountHints(t *testing.T, what string, got []kernel.PrefHint, wantOwners ...kernel.OwnerID) {
	t.Helper()
	if len(got) != len(wantOwners) {
		t.Fatalf("%s: heard %+v, want %d hints for %v", what, got, len(wantOwners), wantOwners)
	}
	for i, owner := range wantOwners {
		want := kernel.PrefHint{Owner: owner, Topic: machinesql.AccountHintTopic}
		if !reflect.DeepEqual(got[i], want) {
			t.Fatalf("%s: hint[%d] = %+v, want %+v", what, i, got[i], want)
		}
	}
}

type nopConn struct{}

func (nopConn) SendCall(context.Context, domain.CallID, domain.Op, http.Header, domain.Epoch, time.Duration) error {
	return nil
}
func (nopConn) SendCancel(context.Context, domain.CallID) error { return nil }
func (nopConn) Ack(context.Context, domain.CallID, kernel.Seq, bool) error {
	return nil
}
func (nopConn) Close(app.CloseReason) error { return nil }

type failingPrefHintsDB struct {
	store.DB
	hints store.Hints
}

func (d failingPrefHintsDB) Hints() store.Hints { return d.hints }

type failingPrefHints struct {
	store.Hints
	err error
}

func (h failingPrefHints) Publish(tx store.Tx, topic string, payload []byte) error {
	if topic == kernel.PrefTopic {
		return h.err
	}
	return h.Hints.Publish(tx, topic, payload)
}

func TestAccountHints(t *testing.T) {
	matrix.Run(t, []store.Migrations{machinesql.Migrations()}, func(t *testing.T, db store.DB) {
		t.Run("TxMutations", func(t *testing.T) { testAccountHintsTxMutations(t, db) })
		t.Run("AppLifecycle", func(t *testing.T) { testAccountHintsAppLifecycle(t, db) })
		t.Run("PublishFailureAbortsTx", func(t *testing.T) { testAccountHintPublishFailureAbortsTx(t, db) })
	})
}

func testAccountHintsTxMutations(t *testing.T, db store.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	st := machinesql.New(db)
	ch := storetest.Subscribe(t, ctx, db, kernel.PrefTopic)

	m := machinetest.PairedMachine("m-hint-tx", "owner-tx", "fp-hint-tx")

	// CreateMachine emits once on insert.
	must(t, "create", do(t, db, st, func(tx app.Tx) error { return tx.CreateMachine(m) }))
	wantAccountHints(t, "CreateMachine", heardAccountHints(t, db, ch), m.Owner())

	// Duplicate ID or fingerprint conflicts and emits nothing.
	wantErr(t, "dup id", do(t, db, st, func(tx app.Tx) error { return tx.CreateMachine(m) }), app.ErrConflict)
	dupFP := machinetest.PairedMachine("m-hint-tx-dup", "owner-other", "fp-hint-tx")
	wantErr(t, "dup fp", do(t, db, st, func(tx app.Tx) error { return tx.CreateMachine(dupFP) }), app.ErrConflict)
	wantAccountHints(t, "conflict CreateMachine", heardAccountHints(t, db, ch))

	// Rolled-back CreateMachine emits nothing.
	rollbackErr := errors.New("abort tx")
	rolled := machinetest.PairedMachine("m-hint-rb", "owner-rb", "fp-hint-rb")
	wantErr(t, "rollback create", do(t, db, st, func(tx app.Tx) error {
		if err := tx.CreateMachine(rolled); err != nil {
			return err
		}
		return rollbackErr
	}), rollbackErr)
	wantAccountHints(t, "rolled-back CreateMachine", heardAccountHints(t, db, ch))

	// SaveMachine at matching version emits once; stale CAS version emits nothing.
	if _, err := m.Rename("renamed-1"); err != nil {
		t.Fatal(err)
	}
	must(t, "save v1", do(t, db, st, func(tx app.Tx) error { return tx.SaveMachine(m, 1) }))
	wantAccountHints(t, "SaveMachine", heardAccountHints(t, db, ch), m.Owner())

	wantErr(t, "save stale", do(t, db, st, func(tx app.Tx) error { return tx.SaveMachine(m, 1) }), app.ErrConflict)
	wantErr(t, "save rollback", do(t, db, st, func(tx app.Tx) error {
		if err := tx.SaveMachine(m, 2); err != nil {
			return err
		}
		return rollbackErr
	}), rollbackErr)
	wantAccountHints(t, "stale/rolled-back SaveMachine", heardAccountHints(t, db, ch))

	// EndHolding advancing ended_epoch emits once for the row's owner.
	now := time.Now().UTC().Truncate(time.Microsecond)
	must(t, "end epoch 3", do(t, db, st, func(tx app.Tx) error {
		return tx.EndHolding(m.ID(), domain.HoldingEnd{Epoch: 3, At: now})
	}))
	wantAccountHints(t, "EndHolding advance", heardAccountHints(t, db, ch), m.Owner())

	// Repeated, older, or unknown-machine EndHolding updates 0 rows and emits nothing.
	must(t, "end same epoch", do(t, db, st, func(tx app.Tx) error {
		return tx.EndHolding(m.ID(), domain.HoldingEnd{Epoch: 3, At: now.Add(time.Second)})
	}))
	must(t, "end older epoch", do(t, db, st, func(tx app.Tx) error {
		return tx.EndHolding(m.ID(), domain.HoldingEnd{Epoch: 2, At: now.Add(2 * time.Second)})
	}))
	must(t, "end absent machine", do(t, db, st, func(tx app.Tx) error {
		return tx.EndHolding("m-does-not-exist", domain.HoldingEnd{Epoch: 1, At: now})
	}))
	wantAccountHints(t, "stale/absent EndHolding", heardAccountHints(t, db, ch))

	// Rolled-back EndHolding emits nothing and leaves ended_epoch unchanged.
	wantErr(t, "rollback end", do(t, db, st, func(tx app.Tx) error {
		if err := tx.EndHolding(m.ID(), domain.HoldingEnd{Epoch: 4, At: now.Add(3 * time.Second)}); err != nil {
			return err
		}
		return rollbackErr
	}), rollbackErr)
	wantAccountHints(t, "rolled-back EndHolding", heardAccountHints(t, db, ch))

	// Next advancing EndHolding emits once.
	must(t, "end epoch 4", do(t, db, st, func(tx app.Tx) error {
		return tx.EndHolding(m.ID(), domain.HoldingEnd{Epoch: 4, At: now.Add(4 * time.Second)})
	}))
	wantAccountHints(t, "EndHolding epoch 4", heardAccountHints(t, db, ch), m.Owner())
}

func testAccountHintsAppLifecycle(t *testing.T, db store.DB) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	svc := service(t, db, "proc-hint", app.PairingConfig{})
	ch := storetest.Subscribe(t, ctx, db, kernel.PrefTopic)

	// RegisterLocal: first insert emits once, idempotent repeat emits nothing.
	_, err := svc.RegisterLocal(ctx, alice.Owner, "install-hint-1", domain.Metadata{Hostname: "desk"})
	must(t, "register local first", err)
	wantAccountHints(t, "RegisterLocal first", heardAccountHints(t, db, ch), alice.Owner)

	_, err = svc.RegisterLocal(ctx, alice.Owner, "install-hint-1", domain.Metadata{Hostname: "desk"})
	must(t, "register local repeat", err)
	wantAccountHints(t, "RegisterLocal repeat", heardAccountHints(t, db, ch))

	// Pairing: Start and Approve do not create a machine yet; FinalizePairing emits once.
	pub, priv := newKey(t)
	sp, err := svc.StartPairing(ctx, pub, domain.Metadata{Hostname: "lap"}, "127.0.0.1")
	must(t, "start pairing", err)
	must(t, "approve pairing", svc.ApprovePairing(ctx, alice, "alice@example.com", app.PairRef{Code: string(sp.Code)}, "Laptop"))
	wantAccountHints(t, "start/approve pairing", heardAccountHints(t, db, ch))

	mid, err := svc.FinalizePairing(ctx, sp.ID, sign(priv, sp.ID, domain.PairActionFinalize))
	must(t, "finalize pairing", err)
	wantAccountHints(t, "FinalizePairing", heardAccountHints(t, db, ch), alice.Owner)

	// Connect helper for valid and invalid handshakes.
	v1 := domain.ProtocolVersion{Major: 1}
	connect := func(k ed25519.PrivateKey) (domain.Epoch, error) {
		nonce, _, err := svc.Challenge()
		must(t, "challenge", err)
		hello := domain.HelloFrame{
			Machine:      mid,
			Version:      v1,
			Capabilities: domain.Capabilities{Exec: true},
		}
		sig := ed25519.Sign(k, domain.HelloSigningBytes(nonce.Value, mid, v1))
		return svc.Connect(ctx, nopConn{}, domain.TransportWS, nonce, hello, sig)
	}

	// Bad signature emits nothing.
	_, wrongKey := newKey(t)
	_, err = connect(wrongKey)
	wantErr(t, "connect bad sig", err, domain.ErrBadSignature)
	wantAccountHints(t, "failed Connect", heardAccountHints(t, db, ch))

	// Valid Connect emits once; takeover Connect emits once.
	ep1, err := connect(priv)
	must(t, "connect 1", err)
	wantAccountHints(t, "Connect 1", heardAccountHints(t, db, ch), alice.Owner)

	ep2, err := connect(priv)
	must(t, "connect takeover", err)
	wantAccountHints(t, "Connect takeover", heardAccountHints(t, db, ch), alice.Owner)

	// Stale epoch Disconnect is a no-op and emits nothing.
	must(t, "disconnect stale", svc.Disconnect(ctx, mid, ep1))
	wantAccountHints(t, "stale Disconnect", heardAccountHints(t, db, ch))

	// Active Disconnect advances ended_epoch and emits once; repeat emits nothing.
	must(t, "disconnect active", svc.Disconnect(ctx, mid, ep2))
	wantAccountHints(t, "Disconnect", heardAccountHints(t, db, ch), alice.Owner)

	must(t, "disconnect repeat", svc.Disconnect(ctx, mid, ep2))
	wantAccountHints(t, "repeat Disconnect", heardAccountHints(t, db, ch))

	// Drain disconnects held connections and emits once.
	_, err = connect(priv)
	must(t, "connect before drain", err)
	wantAccountHints(t, "Connect before Drain", heardAccountHints(t, db, ch), alice.Owner)
	must(t, "drain", svc.Drain(ctx))
	wantAccountHints(t, "Drain", heardAccountHints(t, db, ch), alice.Owner)

	// A drained Service rejects further connects without emitting hints;
	// continue remaining lifecycle checks on a fresh instance.
	_, err = connect(priv)
	wantErr(t, "connect during drain", err, app.ErrLeaseLost)
	wantAccountHints(t, "Connect during Drain", heardAccountHints(t, db, ch))
	svc = service(t, db, "proc-hint-2", app.PairingConfig{})

	// RenameMachine: non-owner fails and emits nothing; owner succeeds and emits once.
	wantErr(t, "rename non-owner", svc.RenameMachine(ctx, bob, mid, "Nope"), domain.ErrNotOwner)
	wantAccountHints(t, "failed RenameMachine", heardAccountHints(t, db, ch))

	must(t, "rename", svc.RenameMachine(ctx, alice, mid, "Work Laptop"))
	wantAccountHints(t, "RenameMachine", heardAccountHints(t, db, ch), alice.Owner)

	// Sweep crash detection: connect, simulate holder process death, Sweep emits once;
	// a second Sweep emits nothing.
	_, err = connect(priv)
	must(t, "connect before crash", err)
	wantAccountHints(t, "Connect before crash", heardAccountHints(t, db, ch), alice.Owner)

	leaseKey := domain.LeaseKey(mid)
	must(t, "expire holder", db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		ghost := "dead-" + leaseKey
		if _, err := query.Of(tx).Exec("INSERT INTO store_processes (holder, expires_at) VALUES (?, ?)", ghost, time.Now().Add(-time.Hour)); err != nil {
			return err
		}
		_, err := query.Of(tx).Exec("UPDATE store_leases SET holder = ? WHERE key = ?", ghost, leaseKey)
		return err
	}))
	must(t, "sweep after crash", svc.Sweep(ctx))
	wantAccountHints(t, "Sweep crash detection", heardAccountHints(t, db, ch), alice.Owner)

	must(t, "sweep repeat", svc.Sweep(ctx))
	wantAccountHints(t, "Sweep repeat", heardAccountHints(t, db, ch))

	// RevokeMachine: non-owner fails and emits nothing; owner succeeds and emits once.
	wantErr(t, "revoke non-owner", svc.RevokeMachine(ctx, bob, mid), domain.ErrNotOwner)
	wantAccountHints(t, "failed RevokeMachine", heardAccountHints(t, db, ch))

	must(t, "revoke", svc.RevokeMachine(ctx, alice, mid))
	wantAccountHints(t, "RevokeMachine", heardAccountHints(t, db, ch), alice.Owner)
}

func testAccountHintPublishFailureAbortsTx(t *testing.T, db store.DB) {
	ctx := context.Background()
	publishErr := errors.New("hint bus unavailable")
	failDB := failingPrefHintsDB{DB: db, hints: failingPrefHints{Hints: db.Hints(), err: publishErr}}
	failStore := machinesql.New(failDB)
	okStore := machinesql.New(db)

	// 1. CreateMachine: publish failure records t.Err() and rolls back the insert.
	mFail := machinetest.PairedMachine("m-pub-fail-create", "owner-fail", "fp-pub-fail-create")
	err := db.InTx(ctx, func(_ context.Context, stx store.Tx) error {
		b := failStore.Bind(stx)
		err := b.CreateMachine(mFail)
		if !errors.Is(b.Err(), publishErr) {
			t.Errorf("CreateMachine tx.Err() = %v, want %v", b.Err(), publishErr)
		}
		return err
	})
	wantErr(t, "CreateMachine publish error", err, publishErr)
	_, _, err = okStore.GetMachine(ctx, mFail.ID())
	wantErr(t, "rolled-back CreateMachine absent", err, app.ErrNotFound)

	// Seed a real machine for SaveMachine and EndHolding failure tests.
	m := machinetest.PairedMachine("m-pub-fail-live", "owner-fail", "fp-pub-fail-live")
	must(t, "seed", do(t, db, okStore, func(tx app.Tx) error { return tx.CreateMachine(m) }))

	// 2. SaveMachine: publish failure records t.Err() and rolls back the update.
	if _, err := m.Rename("should-rollback"); err != nil {
		t.Fatal(err)
	}
	err = db.InTx(ctx, func(_ context.Context, stx store.Tx) error {
		b := failStore.Bind(stx)
		err := b.SaveMachine(m, 1)
		if !errors.Is(b.Err(), publishErr) {
			t.Errorf("SaveMachine tx.Err() = %v, want %v", b.Err(), publishErr)
		}
		return err
	})
	wantErr(t, "SaveMachine publish error", err, publishErr)
	got, ver, err := okStore.GetMachine(ctx, m.ID())
	must(t, "get after failed save", err)
	if got.Name() != "laptop" || ver != 1 {
		t.Fatalf("after failed SaveMachine: name=%q ver=%d, want laptop v1", got.Name(), ver)
	}

	// 3. EndHolding: publish failure records t.Err() and rolls back ended_epoch.
	err = db.InTx(ctx, func(_ context.Context, stx store.Tx) error {
		b := failStore.Bind(stx)
		err := b.EndHolding(m.ID(), domain.HoldingEnd{Epoch: 5, At: time.Now().UTC()})
		if !errors.Is(b.Err(), publishErr) {
			t.Errorf("EndHolding tx.Err() = %v, want %v", b.Err(), publishErr)
		}
		return err
	})
	wantErr(t, "EndHolding publish error", err, publishErr)
	got, _, err = okStore.GetMachine(ctx, m.ID())
	must(t, "get after failed end", err)
	if got.HoldingEnded().Epoch != 0 {
		t.Fatalf("after failed EndHolding: ended_epoch=%d, want 0", got.HoldingEnded().Epoch)
	}
}
