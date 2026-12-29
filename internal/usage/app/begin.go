package app

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/usage/domain"
)

// BeginInput opens the record of one request about to be sent. The
// Attribution's AttemptID is ignored; Begin derives it from Lease.
// Metered, when set, admits the request against the owner's balance on
// the Attribution's channel; nil checks none.
type BeginInput struct {
	RequestID   domain.RequestID
	Lease       kernel.LeaseRef
	Attribution domain.Attribution
	Metered     *Metered
}

// Metered is a channel with a balance per owner: Grant micro-credits on
// the owner's first read. BalanceID, when non-empty and different from
// Attribution.ChannelID, points admission and charging at a shared balance key.
type Metered struct {
	Grant     int64
	BalanceID string
}

// Begin records a request before it is sent. It commits only while Lease
// is current, so every Begin either commits before the attempt-end hook
// sees it or is rejected.
type Begin struct {
	tx    Transactor
	bind  Binder
	clock kernel.Clock
}

func NewBegin(t Transactor, b Binder, c kernel.Clock) *Begin {
	return &Begin{tx: t, bind: b, clock: c}
}

// Do returns nil once the record is committed; only then may the request
// be sent. Errors: store.ErrLeaseLost, domain.ErrBeginConflict,
// domain.ErrInvalidAttribution, domain.ErrCreditsExhausted when a metered
// balance is not above zero (nothing is written), or a storage error.
func (b *Begin) Do(ctx context.Context, in BeginInput) error {
	attr := in.Attribution
	attr.AttemptID = domain.AttemptIDOf(in.Lease)
	if in.Metered != nil && in.Metered.BalanceID != "" && in.Metered.BalanceID != attr.ChannelID {
		attr.BalanceID = in.Metered.BalanceID
	}
	rec, ch, err := domain.Begin(in.RequestID, attr, b.clock.Now())
	if err != nil {
		return err
	}
	// Fenced: a lost COMMIT acknowledgement is redone, and the redo finds
	// its own record through ErrExists -> matchExisting.
	return inTx(ctx, b.tx, b.bind, func(ctx context.Context, r Repos) error {
		err := r.Records().Insert(ctx, rec)
		if errors.Is(err, ErrExists) {
			matched, merr := matchExisting(ctx, r.Records(), in.RequestID, attr)
			if merr != nil {
				return merr
			}
			if !matched {
				return err
			}
			return nil
		}
		if err != nil {
			return err
		}
		if err := r.Rollups().Apply(ctx, domain.RollupDeltas(ch.Transition)); err != nil {
			return err
		}
		return admit(ctx, r.Balances(), attr, in.Metered)
	}, store.Fenced(in.Lease))
}

// admit refuses a request the owner's balance on a metered channel cannot
// pay for. A balance above zero admits it, and it is charged in full when
// it ends, so the owner overdraws by at most the requests in flight. A
// balance that cannot be read refuses it too, as a storage error: an
// unmetered request spends the deployment's money.
func admit(ctx context.Context, b Balances, a domain.Attribution, m *Metered) error {
	if m == nil {
		return nil
	}
	balance, err := b.Admit(ctx, a.Owner, a.ChargeChannel(), m.Grant)
	if err != nil {
		return err
	}
	if balance <= 0 {
		return domain.ErrCreditsExhausted
	}
	return nil
}

// matchExisting reports whether a record of id exists, after checking that
// its Attribution equals attr.
func matchExisting(ctx context.Context, rs Records, id domain.RequestID, attr domain.Attribution) (bool, error) {
	old, _, err := rs.Get(ctx, id)
	if err != nil || old == nil {
		return false, err
	}
	return true, old.MatchBegin(attr)
}
