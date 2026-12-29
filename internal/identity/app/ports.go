// Package app holds the identity use cases: the deployment's sessions
// (Sessions), the authentication hot path (Service: Resolve, revocation
// watching) and the account profile use cases. It declares the ports its data
// adapters implement.
package app

import (
	"context"
	"errors"
	"io"
	"time"

	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

var (
	// ErrNotFound reports a missing row (account, session or avatar).
	ErrNotFound = errors.New("identity/app: not found")
	// ErrVersionConflict reports a lost version CAS.
	ErrVersionConflict = errors.New("identity/app: version conflict")
)

// Accounts stores account snapshots with version CAS; (issuer, subject) is
// unique, so of concurrent Creates only one succeeds. Save emits the
// account-pref-changed Hint in its Tx.
type Accounts interface {
	GetBySubject(ctx context.Context, ref domain.SubjectRef) (domain.Account, uint64, error) // ErrNotFound
	GetByOwner(ctx context.Context, owner kernel.OwnerID) (domain.Account, uint64, error)    // ErrNotFound
	// Create stores acc at version 1, or returns domain.ErrSubjectConflict.
	Create(ctx context.Context, acc domain.Account, e domain.AccountRegistered) error
	// Save returns ErrVersionConflict when the stored version is not expectedVersion.
	Save(ctx context.Context, acc domain.Account, expectedVersion uint64, e domain.ProfileChanged) error
	// SaveTimeZone saves acc and invokes hook (when non-nil) inside the same
	// write transaction after the update and preference hint succeed, passing
	// the transaction's context. Returning an error rolls back the transaction.
	SaveTimeZone(ctx context.Context, acc domain.Account, expectedVersion uint64, e domain.ProfileChanged, hook func(context.Context, store.Tx) error) error
}

// SessionStore keeps the deployment's sessions by the SHA-256 of their
// token; the token itself is never stored.
type SessionStore interface {
	// Create stores s under hash and drops the sessions that ended by
	// s.Created in the same Tx.
	Create(ctx context.Context, hash [32]byte, s domain.Session) error
	Get(ctx context.Context, hash [32]byte) (domain.Session, error) // ErrNotFound
	// GetByIDPrefix reads a session by the 16-byte prefix of its token hash
	// (the binary form of SessionID) without renewing it.
	GetByIDPrefix(ctx context.Context, prefix [16]byte) (domain.Session, error) // ErrNotFound
	// Renew sets the renewal time to at unless the stored one is already
	// after at-domain.SessionRenewEvery, so of concurrent renewals one
	// writes and the others change nothing.
	Renew(ctx context.Context, hash [32]byte, at time.Time) error
	// Delete removes the session and publishes identity.RevokedHint with
	// SessionID(hash) in the same Tx; a missing row is not an error.
	Delete(ctx context.Context, hash [32]byte) error
	// Live returns the subset of sessionIDs that still have a non-expired row
	// at now, queried via indexed prefix ranges on the primary key hash.
	Live(ctx context.Context, sessionIDs []string, now time.Time) (map[string]bool, error)
}

// RevocationFeed is the method subset of store.Hints; store.DB.Hints()
// satisfies it. Hints may be lost, merged or repeated.
type RevocationFeed interface {
	Subscribe(ctx context.Context, topics ...string) <-chan store.Hint
}

// AvatarFiles stores an owner's avatar bytes under domain.AvatarPrefix.
// Every Put writes a new random key; Delete is idempotent.
type AvatarFiles interface {
	Put(ctx context.Context, owner kernel.OwnerID, contentType string, data []byte) (domain.FileKey, error)
	// Open returns the file and its content type; the caller closes it.
	Open(ctx context.Context, owner kernel.OwnerID, key domain.FileKey) (io.ReadCloser, string, error)
	Delete(ctx context.Context, owner kernel.OwnerID, key domain.FileKey) error
}
