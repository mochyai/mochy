package sql_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func testSealBox(t *testing.T) *sealbox.Box {
	t.Helper()
	b, err := sealbox.New(bytes.Repeat([]byte{0x5a}, sealbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// service is one server process over db.
func service(t *testing.T, db store.DB, name string, cfg app.PairingConfig) *app.Service {
	t.Helper()
	st := machinesql.New(db)
	v := domain.ProtocolVersion{Major: 1}
	s, err := app.New(app.Config{Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: testSealBox(t), Holds: db.Process(),
		Clock: wallclock.Clock{}, Supported: domain.Supported{Min: v, Max: v}, Pairing: cfg})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// processes are two server processes over one store: two connections on
// PG, two services on SQLite's one (a second open is locked out).
func processes(t *testing.T, open func(t *testing.T) store.DB, cfg app.PairingConfig) (a, b *app.Service, db store.DB) {
	db = open(t)
	other := db
	if db.Engine() == store.EnginePG {
		other = open(t)
	}
	return service(t, db, "proc-a", cfg), service(t, other, "proc-b", cfg), db
}

func newKey(t *testing.T) (domain.PublicKey, ed25519.PrivateKey) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return domain.PublicKey(pub), priv
}

func sign(k ed25519.PrivateKey, id domain.PairingID, action string) []byte {
	return ed25519.Sign(k, domain.PairSigningBytes(id, action))
}

func countRows(t *testing.T, db store.DB, sql string, args ...any) int {
	t.Helper()
	var n int
	err := db.Read(context.Background(), func(_ context.Context, s store.Snapshot) error {
		return query.Of(s).QueryRow(sql, args...).Scan(&n)
	})
	if err != nil {
		t.Fatal(err)
	}
	return n
}

var (
	alice = kernel.Principal{Owner: "alice", Subject: "alice-sub"}
	bob   = kernel.Principal{Owner: "bob", Subject: "bob-sub"}
)

// TestPairingTwoProcesses: the daemon and the browser reach different
// processes, which see one pairing through the store; finalizing before
// the approval is refused and leaves the pairing open; the machine exists
// once finalized, and the pairing is gone.
func TestPairingTwoProcesses(t *testing.T) {
	matrix.Reopen(t, []store.Migrations{machinesql.Migrations()}, "", func(t *testing.T, open func(t *testing.T) store.DB) {
		a, b, db := processes(t, open, app.PairingConfig{})
		ctx := context.Background()
		pub, key := newKey(t)
		sp, err := a.StartPairing(ctx, pub, domain.Metadata{Hostname: "box", OS: "linux", Arch: "amd64", DaemonVersion: "0.7.0"}, "ip")
		must(t, "start on A", err)
		st, err := a.PollPairing(ctx, sp.ID, sign(key, sp.ID, domain.PairActionPoll))
		if err != nil || st.Approved {
			t.Fatalf("poll before approval = %+v %v", st, err)
		}
		_, err = a.FinalizePairing(ctx, sp.ID, sign(key, sp.ID, domain.PairActionFinalize))
		wantErr(t, "finalize before approval", err, domain.ErrPairingNotApproved)
		pv, err := b.PreviewPairing(ctx, alice, app.PairRef{Code: sp.Code.Display()})
		if err != nil || pv.Meta.Hostname != "box" || pv.Fingerprint != domain.FingerprintOf(pub) {
			t.Fatalf("preview on B = %+v %v", pv, err)
		}
		must(t, "approve on B", b.ApprovePairing(ctx, alice, "alice@example.com", app.PairRef{Code: string(sp.Code)}, "Work"))
		st, err = a.PollPairing(ctx, sp.ID, sign(key, sp.ID, domain.PairActionPoll))
		if err != nil || !st.Approved || st.Approver != "alice@example.com" || st.Name != "Work" || st.Via != domain.PairViaCode {
			t.Fatalf("poll on A after approval on B = %+v %v", st, err)
		}
		id, err := a.FinalizePairing(ctx, sp.ID, sign(key, sp.ID, domain.PairActionFinalize))
		must(t, "finalize on A", err)
		ms, err := b.ListMachines(ctx, alice)
		if err != nil || len(ms) != 1 || ms[0].ID != id || ms[0].Name != "Work" || ms[0].Meta.Arch != "amd64" || ms[0].CreatedAt.IsZero() {
			t.Fatalf("machines on B = %+v %v", ms, err)
		}
		if n := countRows(t, db, `SELECT count(*) FROM machine_pairings`); n != 0 {
			t.Fatalf("%d pairings after finalize", n)
		}
	})
}

// TestPairingTwoProcessesApproveAndFinalizeOnce: two approvals and two
// finalizes of one pairing, each pair at once on both processes: one of
// each succeeds, and one machine exists, the winner's.
func TestPairingTwoProcessesApproveAndFinalizeOnce(t *testing.T) {
	matrix.Reopen(t, []store.Migrations{machinesql.Migrations()}, "", func(t *testing.T, open func(t *testing.T) store.DB) {
		a, b, db := processes(t, open, app.PairingConfig{})
		ctx := context.Background()
		pub, key := newKey(t)
		sp, err := a.StartPairing(ctx, pub, domain.Metadata{Hostname: "box"}, "ip")
		must(t, "start", err)
		svcs := []*app.Service{a, b}
		users := []kernel.Principal{alice, bob}
		refs := []app.PairRef{{Code: string(sp.Code)}, {Token: string(sp.Token)}}
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Go(func() { errs[i] = svcs[i].ApprovePairing(ctx, users[i], string(users[i].Owner), refs[i], "") })
		}
		wg.Wait()
		winner := -1
		for i, err := range errs {
			switch {
			case err == nil:
				winner = i
			case !errors.Is(err, app.ErrPairingNotFound):
				t.Fatalf("approval %d: %v", i, err)
			}
		}
		if winner < 0 || (errs[0] == nil) == (errs[1] == nil) {
			t.Fatalf("approvals %v, want one to win", errs)
		}
		status, err := a.PollPairing(ctx, sp.ID, sign(key, sp.ID, domain.PairActionPoll))
		wantVia := domain.PairViaCode
		if winner == 1 {
			wantVia = domain.PairViaLink
		}
		if err != nil || !status.Approved || status.Approver != string(users[winner].Owner) || status.Via != wantVia {
			t.Fatalf("winning approval: %+v %v", status, err)
		}
		for i := range 2 {
			wg.Go(func() { _, errs[i] = svcs[i].FinalizePairing(ctx, sp.ID, sign(key, sp.ID, domain.PairActionFinalize)) })
		}
		wg.Wait()
		if (errs[0] == nil) == (errs[1] == nil) || !errors.Is(errors.Join(errs...), app.ErrPairingNotFound) {
			t.Fatalf("finalizes %v, want one to win", errs)
		}
		for i, u := range users {
			want := 0
			if i == winner {
				want = 1
			}
			if n := countRows(t, db, `SELECT count(*) FROM machine_machines WHERE owner = ?`, string(u.Owner)); n != want {
				t.Fatalf("%s has %d machines, want %d", u.Owner, n, want)
			}
		}
	})
}

// TestPairingMachineLimitHoldsConcurrently: finalizes racing on both
// processes never pass the owner's limit, since each counts and creates
// under the owner's lock.
func TestPairingMachineLimitHoldsConcurrently(t *testing.T) {
	matrix.Reopen(t, []store.Migrations{machinesql.Migrations()}, "", func(t *testing.T, open func(t *testing.T) store.DB) {
		a, b, db := processes(t, open, app.PairingConfig{MaxMachinesPerUser: 2})
		ctx := context.Background()
		type pending struct {
			id  domain.PairingID
			key ed25519.PrivateKey
		}
		var ps []pending
		for range 5 {
			pub, key := newKey(t)
			sp, err := a.StartPairing(ctx, pub, domain.Metadata{Hostname: "box"}, "ip")
			must(t, "start", err)
			must(t, "approve", b.ApprovePairing(ctx, alice, "a", app.PairRef{Code: string(sp.Code)}, ""))
			ps = append(ps, pending{sp.ID, key})
		}
		var wg sync.WaitGroup
		for i, p := range ps {
			s := []*app.Service{a, b}[i%2]
			wg.Go(func() {
				_, err := s.FinalizePairing(ctx, p.id, sign(p.key, p.id, domain.PairActionFinalize))
				if err != nil && !errors.Is(err, domain.ErrMachineLimit) {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		if n := countRows(t, db, `SELECT count(*) FROM machine_machines WHERE owner = ?`, "alice"); n != 2 {
			t.Fatalf("alice has %d machines, want the limit 2", n)
		}
	})
}

// TestPairingStoresTokenDigest: the link token skips the daemon's own
// prompt, so the store keeps only its digest.
func TestPairingStoresTokenDigest(t *testing.T) {
	matrix.Reopen(t, []store.Migrations{machinesql.Migrations()}, "", func(t *testing.T, open func(t *testing.T) store.DB) {
		a, _, db := processes(t, open, app.PairingConfig{})
		pub, _ := newKey(t)
		sp, err := a.StartPairing(context.Background(), pub, domain.Metadata{}, "ip")
		must(t, "start", err)
		if n := countRows(t, db, `SELECT count(*) FROM machine_pairings WHERE token_digest = ?`, []byte(sp.Token.Digest())); n != 1 {
			t.Fatal("the token's digest is not stored")
		}
		if n := countRows(t, db, `SELECT count(*) FROM machine_pairings WHERE token_digest = ?`, []byte(sp.Token)); n != 0 {
			t.Fatal("the raw token is stored")
		}
	})
}
