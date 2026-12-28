package data_test

import (
	"crypto/rand"
	identitydata "github.com/mochyai/mochy/internal/identity/data"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"testing"
	"time"
)

func TestMigrationParity(t *testing.T) {
	matrix.CheckMigrationParity(t, []store.Migrations{identitydata.Migrations()})
}

func TestRepository(t *testing.T) {
	matrix.Run(t, []store.Migrations{identitydata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"AccountRoundTrip", testAccountRoundTrip},
			{"AccountCreateConflict", testAccountCreateConflict},
			{"AccountSaveCAS", testAccountSaveCAS},
			{"AccountSaveHint", testAccountSaveHint},
			{"AccountLegacyColumns", testAccountLegacyColumns},
			{"SessionRoundTrip", testSessionRoundTrip},
			{"SessionRenew", testSessionRenew},
			{"SessionDeleteHint", testSessionDeleteHint},
			{"SessionAdminDelete", testSessionAdminDelete},
			{"SessionLive", testSessionLive},
			{"SessionPruneMatchesLiveness", testSessionPruneMatchesLiveness},
			{"SessionRenewNeverMovesBack", testSessionRenewNeverMovesBack},
			{"SessionVerifyAtAbsoluteEnd", testSessionVerifyAtAbsoluteEnd},
			{"FirstLoginRace", testFirstLoginRace},
			{"Names", testNames},
			{"LoginStateRoundTrip", testLoginStateRoundTrip},
			{"LoginStateHashed", testLoginStateHashed},
			{"LoginStateConcurrentTake", testLoginStateConcurrentTake},
			{"LoginStatePutPrunes", testLoginStatePutPrunes},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

var now = time.Now().UTC().Truncate(time.Microsecond)

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// uniq returns a fresh id so cases sharing one database never collide.
func uniq() string { return rand.Text() }

func newAccount(t *testing.T, issuer string, name string) domain.Account {
	t.Helper()
	u := uniq()
	ref, err := domain.NewSubjectRef(issuer, "sub-"+u)
	must(t, "subject ref", err)
	owner, err := kernel.ParseID[kernel.OwnerID]("own-" + u)
	must(t, "owner id", err)
	acc, _, err := domain.Register(ref, owner, name)
	must(t, "register", err)
	return acc
}
