package app

import (
	"errors"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/work/domain"
)

// LocalClaim names an item a Tx just created, to claim here.
type LocalClaim struct {
	Kind     domain.KindName
	ItemID   domain.ItemID
	FenceKey string
}

// ClaimLocal claims one known item for this process in the Tx that made
// it, and runs it here: the admitting process runs a new run's first
// attempt itself, as the old system did, and a background call's await
// runs where the call does. It shares ClaimLoop's slots, claim mark,
// Hold and draining switch, and runs the attempt on the run ctx ClaimLoop
// runs with, not the caller's, so the attempt outlives the request and
// Drain waits for it.
type ClaimLocal struct {
	Items   Items
	Clock   kernel.Clock
	Kinds   *Registry
	Process *Process
	Attempt RunAttempt
}

// ErrNoLocalSlot: ClaimLocal.In cannot run the item here: the process
// drains or has no running ClaimLoop, or the kind has no free slot.
var ErrNoLocalSlot = errors.New("work: no local slot for the claim")

// In claims c, an item created earlier in tx, as this process in tx, and
// runs its attempt here once tx commits. The claim commits with the
// writes that made the item, so the item is never Scheduled to another
// process, and a takeover finds its holder's death. ErrNoLocalSlot
// writes nothing: the caller fails tx or leaves the item Scheduled. A tx
// that ends without commit gives the slot and the Hold back. A redo of
// tx's fn calls In again.
func (u ClaimLocal) In(tx store.Tx, c LocalClaim) error {
	reg, err := u.Kinds.Lookup(c.Kind)
	if err != nil {
		return err
	}
	run, ok := u.Process.take(c.Kind, c.ItemID)
	if !ok {
		return ErrNoLocalSlot
	}
	held, done := u.Process.live.Hold(run, c.FenceKey)
	in, err := u.Items.AcquireTx(held, tx, c.ItemID, u.Clock.Now())
	if err != nil {
		done()
		u.Process.untake(c.Kind, c.ItemID)
		return err
	}
	committed := false
	tx.OnCommit(func() {
		committed = true
		u.Process.opts.Metrics.IncWorkClaim(string(c.Kind), "local")
		go func() {
			defer u.Process.untake(c.Kind, c.ItemID)
			defer done()
			u.Attempt.Do(held, in, reg)
		}()
	})
	go func() {
		<-tx.Done() // after OnCommit, which set committed before it closed
		if !committed {
			done()
			u.Process.releaseUncommitted(c.Kind, c.ItemID)
		}
	}()
	return nil
}
