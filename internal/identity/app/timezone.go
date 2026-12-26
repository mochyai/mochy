package app

import (
	"context"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/identity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// TimeZone is the IANA name of owner's time zone, "" when the user has
// none or the deployment has no account for owner.
func (u *Profiles) TimeZone(ctx context.Context, owner kernel.OwnerID) (string, error) {
	acc, _, err := u.accounts.GetByOwner(ctx, owner)
	switch {
	case errors.Is(err, ErrNotFound):
		return "", nil
	case err != nil:
		return "", fmt.Errorf("identity/app: time zone: %w", err)
	}
	return string(acc.TimeZone()), nil
}

// SetTimeZone sets the caller's time zone to name, which
// domain.ParseTimeZone takes; anything else is domain.ErrInvalidTimeZone.
// The same zone writes nothing. A write that loses its version race reads
// again and tries once more; losing twice is ErrVersionConflict.
func (u *Profiles) SetTimeZone(ctx context.Context, p kernel.Principal, name string) error {
	zone, err := domain.ParseTimeZone(name)
	if err != nil {
		return err
	}
	for retried := false; ; retried = true {
		acc, ver, err := u.accounts.GetByOwner(ctx, p.Owner)
		if err != nil {
			return fmt.Errorf("identity/app: set time zone: %w", err)
		}
		ev, changed := acc.SetTimeZone(zone)
		if !changed {
			return nil
		}
		var hook func(context.Context, store.Tx) error
		if u.tzHook != nil {
			owner, tz := acc.Owner(), string(zone)
			hook = func(txCtx context.Context, tx store.Tx) error { return u.tzHook(txCtx, tx, owner, tz) }
		}
		err = u.accounts.SaveTimeZone(ctx, acc, ver, ev, hook)
		switch {
		case errors.Is(err, ErrVersionConflict) && !retried:
			continue
		case err != nil:
			return fmt.Errorf("identity/app: set time zone: %w", err)
		}
		return nil
	}
}
