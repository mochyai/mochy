package app

import (
	"context"

	"github.com/mochyai/mochy/internal/work/domain"
)

// start opens the claim state for ClaimLoop's run: each kind's slots, and
// ctx as the run ctx every attempt, a local one included, runs on.
func (p *Process) start(ctx context.Context, kinds *Registry) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, n := range kinds.Names() {
		k, _ := kinds.Lookup(n) // n came from kinds.Names() so lookup cannot miss
		p.free[n] = k.MaxConcurrent
	}
	p.run = ctx
}

// close stops new claims and waits for every attempt started under the
// claim state. Every take happens before close under mu, so the group's
// Add never races its Wait.
func (p *Process) close() {
	p.mu.Lock()
	p.run = nil
	p.mu.Unlock()
	p.attempts.Wait()
}

// take checks and marks id under the lock, with the slot and the
// draining switch: it takes one of kind's slots and returns the run ctx.
// It refuses an item already being claimed or running here, no free slot,
// a draining process, and a process whose ClaimLoop is not running.
func (p *Process) take(kind domain.KindName, id domain.ItemID) (context.Context, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.run == nil || p.run.Err() != nil || p.draining || p.free[kind] <= 0 {
		return nil, false
	}
	if _, running := p.slots[id]; running {
		return nil, false
	}
	if _, claiming := p.claiming[id]; claiming {
		return nil, false
	}
	p.claiming[id] = claimEntry{kind: kind}
	p.free[kind]--
	p.attempts.Add(1)
	return p.run, true
}

// untake gives back a take and wakes the claim loop.
func (p *Process) untake(kind domain.KindName, id domain.ItemID) {
	p.giveBack(kind, id, true)
}

// releaseUncommitted gives back a ClaimLocal take whose Tx ended without
// running OnCommit (rollback or ErrCommitUnknown). If an orphan pass skipped
// id while it was still in claiming (Resync racing Tx.Done cleanup), kind is
// re-armed for an orphan pass so the committed orphan cannot be missed.
func (p *Process) releaseUncommitted(kind domain.KindName, id domain.ItemID) {
	p.mu.Lock()
	c := p.claiming[id]
	delete(p.claiming, id)
	p.free[kind]++
	if c.orphanSkipped {
		p.orphanNotify[kind] = struct{}{}
	}
	p.mu.Unlock()
	p.attempts.Done()
	p.signal()
}

// freeForKind reports the current free slot count for kind.
func (p *Process) freeForKind(kind domain.KindName) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.free[kind]
}

func (p *Process) giveBack(kind domain.KindName, id domain.ItemID, wake bool) {
	p.mu.Lock()
	delete(p.claiming, id)
	p.free[kind]++
	p.mu.Unlock()
	p.attempts.Done()
	if wake {
		p.signal()
	}
}

// hasFree lists the kinds with a free slot and their total.
func (p *Process) hasFree() ([]domain.KindName, int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	var kinds []domain.KindName
	n := 0
	for k, f := range p.free {
		if f > 0 {
			kinds = append(kinds, k)
			n += f
		}
	}
	return kinds, n
}

func (p *Process) signal() {
	select {
	case p.released <- struct{}{}:
	default:
	}
}
