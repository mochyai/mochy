package data

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mochyai/mochy/internal/identity/app"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// HintTopic is the pref hint topic of a profile change: a reader of it
// re-reads the profile.
const HintTopic = "identity"

// Accounts implements app.Accounts.
type Accounts struct{ db store.DB }

var _ app.Accounts = (*Accounts)(nil)

func NewAccounts(db store.DB) *Accounts { return &Accounts{db: db} }

const accountCols = `issuer, subject, owner, display_name, avatar_kind, avatar_key, time_zone, version`

// legacyAuthority fills the columns the previous release still reads:
// authority "local" keeps it from overwriting the profile with IdP claims
// after a rollback, and avatar_url stays empty. Both go a release later.
const legacyAuthority = "local"

func (a *Accounts) GetBySubject(ctx context.Context, ref domain.SubjectRef) (domain.Account, uint64, error) {
	return a.get(ctx, `SELECT `+accountCols+` FROM identity_accounts WHERE issuer = ? AND subject = ?`, ref.Issuer, ref.Subject)
}

func (a *Accounts) GetByOwner(ctx context.Context, owner kernel.OwnerID) (domain.Account, uint64, error) {
	return a.get(ctx, `SELECT `+accountCols+` FROM identity_accounts WHERE owner = ?`, owner)
}

func (a *Accounts) get(ctx context.Context, stmt string, args ...any) (domain.Account, uint64, error) {
	var (
		s   domain.AccountSnapshot
		ver int64
	)
	err := a.db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		s, ver = domain.AccountSnapshot{}, 0
		q := query.Of(rh)

		return q.QueryRow(stmt, args...).Scan(&s.Ref.Issuer, &s.Ref.Subject, &s.Owner,
			&s.DisplayName, &s.Avatar.Kind, &s.Avatar.Key, &s.TimeZone, &ver)
	})
	if errors.Is(err, store.ErrNotFound) {
		return domain.Account{}, 0, fmt.Errorf("identity/data: account: %w", app.ErrNotFound)
	}
	if err != nil {
		return domain.Account{}, 0, fmt.Errorf("identity/data: read account: %w", err)
	}
	if s.Avatar.Kind != domain.AvatarFile {
		// An IdP URL the previous release stored is no avatar: the next
		// login fills it as a file.
		s.Avatar = domain.AvatarRef{}
	}
	return domain.RestoreAccount(s), uint64(ver), nil
}

var _ app.Names = (*Accounts)(nil)

// Names reads the subject and display name of owners in one query.
func (a *Accounts) Names(ctx context.Context, owners []kernel.OwnerID) (map[kernel.OwnerID]app.Entry, error) {
	out := make(map[kernel.OwnerID]app.Entry, len(owners))
	if len(owners) == 0 {
		return out, nil
	}
	args := make([]any, len(owners))
	for i, o := range owners {
		args[i] = string(o)
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(owners)), ", ")
	err := a.db.Read(ctx, func(_ context.Context, rh store.Snapshot) error {
		out = make(map[kernel.OwnerID]app.Entry, len(owners))
		rows, err := query.Of(rh).Query(`SELECT owner, subject, display_name FROM identity_accounts WHERE owner IN (`+marks+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var o kernel.OwnerID
			var e app.Entry
			if err := rows.Scan(&o, &e.Subject, &e.DisplayName); err != nil {
				return err
			}
			out[o] = e
		}
		return rows.Err()
	})
	if err != nil {
		return nil, fmt.Errorf("identity/data: names: %w", err)
	}
	return out, nil
}

// Create inserts acc at version 1. A row already holding the subject (or,
// by an astronomically unlikely id collision, the owner) is a conflict.
func (a *Accounts) Create(ctx context.Context, acc domain.Account, _ domain.AccountRegistered) error {
	s := acc.Snapshot()
	err := a.db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
		res, err := query.Of(tx).Exec(`INSERT INTO identity_accounts (`+accountCols+`, authority, avatar_url)
			VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, '') ON CONFLICT DO NOTHING`,
			s.Ref.Issuer, s.Ref.Subject, s.Owner, s.DisplayName, s.Avatar.Kind, s.Avatar.Key, s.TimeZone, legacyAuthority)
		if err != nil {
			return err
		}
		if err := query.ExpectOne(res); err != nil {
			if errors.Is(err, store.ErrVersionConflict) {
				return domain.ErrSubjectConflict
			}
			return err
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("identity/data: create account: %w", err)
	}
	return nil
}

// Save writes the profile of acc when the stored version is expectedVersion
// and publishes the pref hint for its owner in the same Tx.
func (a *Accounts) Save(ctx context.Context, acc domain.Account, expectedVersion uint64, e domain.ProfileChanged) error {
	return a.SaveTimeZone(ctx, acc, expectedVersion, e, nil)
}

// SaveTimeZone writes acc like Save and runs hook (when non-nil) inside the
// same write transaction with the transaction's context.
func (a *Accounts) SaveTimeZone(ctx context.Context, acc domain.Account, expectedVersion uint64, _ domain.ProfileChanged, hook func(context.Context, store.Tx) error) error {
	s := acc.Snapshot()
	err := a.db.InTx(ctx, func(txCtx context.Context, tx store.Tx) error {
		res, err := query.Of(tx).Exec(`UPDATE identity_accounts
			SET display_name = ?, avatar_kind = ?, avatar_url = '', avatar_key = ?, time_zone = ?, authority = ?, version = version + 1
			WHERE issuer = ? AND subject = ? AND version = ?`,
			s.DisplayName, s.Avatar.Kind, s.Avatar.Key, s.TimeZone, legacyAuthority, s.Ref.Issuer, s.Ref.Subject, expectedVersion)
		if err != nil {
			return err
		}
		if err := query.ExpectOne(res); err != nil {
			if errors.Is(err, store.ErrVersionConflict) {
				return app.ErrVersionConflict
			}
			return err
		}
		b, err := kernel.PrefHint{Owner: s.Owner, Topic: HintTopic}.Encode()
		if err != nil {
			return err
		}
		if err := a.db.Hints().Publish(tx, kernel.PrefTopic, b); err != nil {
			return err
		}
		if hook != nil {
			return hook(txCtx, tx)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("identity/data: save account: %w", err)
	}
	return nil
}
