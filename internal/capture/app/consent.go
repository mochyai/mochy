package app

import (
	"context"
	"errors"
	"time"

	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// ConsentView is an owner's current switch.
type ConsentView struct {
	On    bool
	Since time.Time
}

// Consent holds the SetConsent and GetConsent use cases.
type Consent struct {
	repo  ConsentStore
	clock kernel.Clock
}

// ConsentStore is ConsentRepo plus its reads and writes inside a caller's
// tx, for SetIn.
type ConsentStore interface {
	ConsentRepo
	GetIn(tx store.Tx, owner kernel.OwnerID) (domain.ConsentLedger, Version, error)
	SaveIn(tx store.Tx, l domain.ConsentLedger, expected Version, evs []domain.ConsentEvent) error
}

func NewConsent(repo ConsentStore, clock kernel.Clock) *Consent {
	return &Consent{repo: repo, clock: clockOrWall(clock)}
}

const casRetries = 3

func (c *Consent) Set(ctx context.Context, p kernel.Principal, on bool) (ConsentView, error) {
	var err error
	for range casRetries {
		var l domain.ConsentLedger
		var v Version
		if l, v, err = c.repo.Get(ctx, p.Owner); err != nil {
			return ConsentView{}, err
		}
		evs := c.switchTo(&l, v, p.Owner, on)
		if len(evs) > 0 {
			err = c.repo.Save(ctx, l, v, evs)
		}
		if err == nil {
			return viewOf(l), nil
		}
		if !errors.Is(err, ErrVersionConflict) {
			return ConsentView{}, err
		}
	}
	return ConsentView{}, err
}

// SetIn is Set inside the caller's tx, so the switch commits with the
// caller's other writes; a lost CAS is ErrVersionConflict, left to the
// caller to redo.
func (c *Consent) SetIn(tx store.Tx, p kernel.Principal, on bool) (ConsentView, error) {
	l, v, err := c.repo.GetIn(tx, p.Owner)
	if err != nil {
		return ConsentView{}, err
	}
	if evs := c.switchTo(&l, v, p.Owner, on); len(evs) > 0 {
		if err := c.repo.SaveIn(tx, l, v, evs); err != nil {
			return ConsentView{}, err
		}
	}
	return viewOf(l), nil
}

// switchTo applies the switch to l, the ledger read at version v.
func (c *Consent) switchTo(l *domain.ConsentLedger, v Version, owner kernel.OwnerID, on bool) []domain.ConsentEvent {
	if v == 0 {
		*l = domain.NewConsentLedger(owner)
	}
	if on {
		return l.OptIn(c.clock.Now())
	}
	return l.OptOut(c.clock.Now())
}

func (c *Consent) Get(ctx context.Context, p kernel.Principal) (ConsentView, error) {
	l, _, err := c.repo.Get(ctx, p.Owner)
	if err != nil {
		return ConsentView{}, err
	}
	return viewOf(l), nil
}

func viewOf(l domain.ConsentLedger) ConsentView {
	on, since := l.On()
	return ConsentView{On: on, Since: since}
}
