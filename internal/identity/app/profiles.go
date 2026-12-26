package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// Profiles holds the account profile use cases. The deployment is the
// only authority over a profile: a login fills what is still empty
// (fill), and after that only these use cases change it.
type Profiles struct {
	accounts Accounts
	files    AvatarFiles
	log      *slog.Logger
	tzHook   func(ctx context.Context, tx store.Tx, owner kernel.OwnerID, timeZone string) error
}

// NewProfiles returns the profile use cases; every argument is required.
func NewProfiles(accounts Accounts, files AvatarFiles, log *slog.Logger) *Profiles {
	return &Profiles{accounts: accounts, files: files, log: log}
}

// SetTimeZoneHook registers a callback invoked inside the same write transaction
// when SetTimeZone commits a new time zone. Must be set before serving traffic.
func (u *Profiles) SetTimeZoneHook(fn func(ctx context.Context, tx store.Tx, owner kernel.OwnerID, timeZone string) error) {
	u.tzHook = fn
}

// UpdateDisplayName sets the caller's display name. It returns
// domain.ErrInvalidDisplayName, or ErrVersionConflict when a concurrent
// edit won.
func (u *Profiles) UpdateDisplayName(ctx context.Context, p kernel.Principal, name string) error {
	acc, ver, err := u.accounts.GetByOwner(ctx, p.Owner)
	if err != nil {
		return fmt.Errorf("identity/app: update display name: %w", err)
	}
	ev, changed, err := acc.SetDisplayName(name)
	if err != nil || !changed {
		return err
	}
	if err := u.accounts.Save(ctx, acc, ver, ev); err != nil {
		return fmt.Errorf("identity/app: update display name: %w", err)
	}
	return nil
}

// SetAvatar stores data as the caller's avatar under a new key. The
// previous file is deleted after the account is saved; on a failed save
// the new file is deleted instead. A type or size the policy refuses is
// domain.ErrAvatarRejected.
func (u *Profiles) SetAvatar(ctx context.Context, p kernel.Principal, contentType string, data []byte) error {
	if err := domain.CheckAvatar(contentType, int64(len(data)), domain.DefaultAvatarPolicy); err != nil {
		return err
	}
	acc, ver, err := u.accounts.GetByOwner(ctx, p.Owner)
	if err != nil {
		return fmt.Errorf("identity/app: set avatar: %w", err)
	}
	old := acc.Avatar()
	added, ev, err := u.putAvatar(ctx, &acc, contentType, data)
	if err == nil {
		err = u.accounts.Save(ctx, acc, ver, ev)
	}
	if err != nil {
		// When the commit outcome is unknown the account row may already point
		// at added, so leave the new blob intact rather than creating a broken
		// avatar reference.
		if !errors.Is(err, store.ErrCommitUnknown) {
			u.dropFile(ctx, acc.Owner(), added)
		}
		return fmt.Errorf("identity/app: set avatar: %w", err)
	}
	u.dropFile(ctx, acc.Owner(), old)
	return nil
}

// ClearAvatar removes the caller's avatar and then its file.
func (u *Profiles) ClearAvatar(ctx context.Context, p kernel.Principal) error {
	acc, ver, err := u.accounts.GetByOwner(ctx, p.Owner)
	if err != nil {
		return fmt.Errorf("identity/app: clear avatar: %w", err)
	}
	old := acc.Avatar()
	ev, changed := acc.ClearAvatar()
	if !changed {
		return nil
	}
	if err := u.accounts.Save(ctx, acc, ver, ev); err != nil {
		return fmt.Errorf("identity/app: clear avatar: %w", err)
	}
	u.dropFile(ctx, acc.Owner(), old)
	return nil
}

// Avatar opens the avatar of ref's account and returns its content type;
// ErrNotFound when the subject is unknown or has none.
func (u *Profiles) Avatar(ctx context.Context, ref domain.SubjectRef) (io.ReadCloser, string, error) {
	acc, _, err := u.accounts.GetBySubject(ctx, ref)
	if err != nil {
		return nil, "", fmt.Errorf("identity/app: avatar: %w", err)
	}
	av := acc.Avatar()
	if av.Kind != domain.AvatarFile {
		return nil, "", fmt.Errorf("identity/app: avatar: %w", ErrNotFound)
	}
	return u.files.Open(ctx, acc.Owner(), av.Key)
}

// fill takes the login's name and picture for the fields acc still lacks
// and saves acc once. It never fails the login: a picture the policy
// refuses is skipped, and any failure only logs.
func (u *Profiles) fill(ctx context.Context, acc domain.Account, ver uint64, c identity.ProfileClaims) {
	ev, changed := acc.FillName(c.DisplayName)
	var added domain.AvatarRef
	if pic := c.Picture; pic != nil && acc.Avatar().Kind == domain.AvatarNone {
		ct := http.DetectContentType(pic.Data)
		if domain.CheckAvatar(ct, int64(len(pic.Data)), domain.DefaultAvatarPolicy) == nil {
			a, picEv, err := u.putAvatar(ctx, &acc, ct, pic.Data)
			if err != nil {
				u.log.WarnContext(ctx, "identity: store the login's avatar", "owner", acc.Owner(), "err", err)
			} else {
				added, ev, changed = a, picEv, true
			}
		}
	}
	if !changed {
		return
	}
	if err := u.accounts.Save(ctx, acc, ver, ev); err != nil {
		if !errors.Is(err, store.ErrCommitUnknown) {
			u.dropFile(ctx, acc.Owner(), added)
		}
		u.log.WarnContext(ctx, "identity: fill the profile at login", "owner", acc.Owner(), "err", err)
	}
}

// putAvatar writes data as a new file and points acc at it; the returned
// ref is the new file, to drop if acc is not saved.
func (u *Profiles) putAvatar(ctx context.Context, acc *domain.Account, contentType string, data []byte) (domain.AvatarRef, domain.ProfileChanged, error) {
	key, err := u.files.Put(ctx, acc.Owner(), contentType, data)
	if err != nil {
		return domain.AvatarRef{}, domain.ProfileChanged{}, fmt.Errorf("put avatar: %w", err)
	}
	added := domain.AvatarRef{Kind: domain.AvatarFile, Key: key}
	ev, _, err := acc.SetAvatar(key)
	if err != nil {
		u.dropFile(ctx, acc.Owner(), added)
		return domain.AvatarRef{}, domain.ProfileChanged{}, err
	}
	return added, ev, nil
}

// dropFile deletes an avatar file nothing points at; failure only logs.
func (u *Profiles) dropFile(ctx context.Context, owner kernel.OwnerID, av domain.AvatarRef) {
	if av.Kind != domain.AvatarFile {
		return
	}
	if err := u.files.Delete(ctx, owner, av.Key); err != nil {
		u.log.WarnContext(ctx, "identity: delete avatar file", "owner", owner, "key", av.Key, "err", err)
	}
}
