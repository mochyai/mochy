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
	p.claiming[id] = struct{}{}
	p.free[kind]--
	p.attempts.Add(1)
	return p.run, true
}

// cancelClaim undoes a take that never reached RunAttempt.Do (Acquire error
// or uncommitted ClaimLocal). It clears claiming BEFORE calling done so any
// subsequent store renewal that observes the released Hold and publishes a
// Resync happens strictly after id left claiming, while still completing done
// BEFORE attempts.Done so Process.close's Wait covers the Hold release.
func (p *Process) cancelClaim(kind domain.KindName, id domain.ItemID, done func(), wake bool) {
	p.mu.Lock()
	delete(p.claiming, id)
	p.free[kind]++
	p.mu.Unlock()
	if done != nil {
		done()
	}
	p.attempts.Done()
	if wake {
		p.signal()
	}
}

// finishAttempt returns the slot of an attempt that entered RunAttempt.Do
// (whose p.register already cleared claiming under p.mu) without touching
// claiming, so an older attempt's teardown can never erase a newer claim mark.
func (p *Process) finishAttempt(kind domain.KindName) {
	p.mu.Lock()
	p.free[kind]++
	p.mu.Unlock()
	p.attempts.Done()
	p.signal()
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
