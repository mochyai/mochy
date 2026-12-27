package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/mochyai/mochy/internal/store"
)

// start registers the first identity and starts the timer.
func (p *process) start(ctx context.Context) error {
	wait, err := p.register(ctx)
	if err != nil {
		return fmt.Errorf("store: register the process: %w", err)
	}
	// The timer is not running yet, so peers is register's read.
	p.mu.Lock()
	p.alone = len(p.peers) == 0
	p.mu.Unlock()
	live := p.bus.Subscribe(p.life, store.LivenessTopic)
	go p.loop(live, wait)
	return nil
}

// loop is the one timer of the process. It fires at the earlier of the
// next renewal and the first expiry among the other live holders, so a
// holder that dies without a word is seen within one timer period of its
// expiry. A liveness Hint (another process retired or re-registered) is
// passed on as a local Resync, so readers take its keys over at once.
func (p *process) loop(live <-chan store.Hint, wait time.Duration) {
	defer close(p.exited)
	t := time.NewTimer(wait)
	defer t.Stop()
	for {
		select {
		case <-p.quit:
			return
		case <-t.C:
		case <-p.kick:
		case h, ok := <-live:
			if !ok {
				live = nil
			} else if !h.IsResync() {
				p.bus.Resync()
			}
			continue
		}
		if p.life.Err() != nil {
			return
		}
		next := p.tick()
		if p.life.Err() != nil {
			return
		}
		t.Reset(next)
	}
}

// tick does what the state asks and returns the wait until the next.
func (p *process) tick() time.Duration {
	p.mu.Lock()
	retired, registered, draining := p.retired, p.registered, p.old != nil
	p.mu.Unlock()
	switch {
	case retired:
		return time.Hour
	case !registered && draining:
		return p.ttl / 3
	case !registered:
		wait, err := p.register(p.life)
		if err != nil {
			slog.Warn("store: re-registering the process", "err", err)
			return p.ttl / 3
		}
		return wait
	}
	return p.renew()
}

// expirySlack puts the timer past a peer's expiry, which the DB compares
// strictly.
const expirySlack = time.Millisecond

// next is the wait until the timer's next run: the next renewal, or just
// past the first expiry among the peers when that comes earlier. A peer
// that renews on time always expires later than the next renewal, so an
// idle process runs its renewal only.
func (p *process) next(first time.Duration) time.Duration {
	if first > 0 {
		return min(p.ttl/3, first+expirySlack)
	}
	return p.ttl / 3
}

// see records the live peers and reports whether one seen alive before is
// no longer: its row expired or was marked dead. A Hint it committed but
// did not send before it died is then lost, so readers must re-read.
func (p *process) see(peers []string) (gone bool) {
	now := make(map[string]bool, len(peers))
	for _, h := range peers {
		now[h] = true
	}
	for h := range p.peers {
		if !now[h] {
			gone = true
		}
	}
	p.peers = now
	return gone
}

// renew extends the row and lets go of the keys this identity holds but no
// longer uses. Failing past 2/3 TTL since the last renewal, or finding the
// row expired or dead, stops the identity. Wall-clock timestamps (monotonic
// reading stripped) are used so host sleep advances the liveness budget.
func (p *process) renew() time.Duration {
	p.mu.Lock()
	id := p.cur
	p.mu.Unlock()
	at := time.Now().Round(0)
	var dead bool
	var let int
	var peers []string
	var first time.Duration
	err := p.run(p.life, func(t *tx) error {
		dead, let = false, 0
		ok, err := p.repo.Renew(t, id.holder, p.ttl)
		if err != nil || !ok {
			dead = err == nil
			return err
		}
		owned, err := p.repo.Owned(t, id.holder)
		if err != nil {
			return err
		}
		for _, ref := range owned {
			if p.inUse(id, ref.Key) {
				continue
			}
			if done, err := p.repo.Let(t, ref, id.holder); err != nil {
				return err
			} else if done {
				let++
			}
		}
		if err := p.repo.Purge(t, p.ttl); err != nil {
			return err
		}
		peers, first, err = p.repo.Peers(t, id.holder)
		return err
	})
	if p.life.Err() != nil {
		return 0
	}
	switch {
	case dead:
		p.selfStop(id, "liveness row expired or dead")
		return 0
	case err == nil:
		p.renewed = at
		gone := p.see(peers)
		if let > 0 {
			slog.Info("store: let go of unused keys", "holder", id.holder, "keys", let)
		}
		if gone {
			p.livenessMetrics().IncStoreLivenessEvent("peer_expired")
			slog.Info("store: a live holder expired or was marked dead", "holder", id.holder)
		}
		if let > 0 || gone || p.pendingResync {
			p.pendingResync = false
			p.bus.Resync()
		}
		return p.next(first)
	}
	if let > 0 && errors.Is(err, store.ErrCommitUnknown) {
		p.pendingResync = true
	}
	elapsed := time.Now().Round(0).Sub(p.renewed)
	if elapsed >= p.ttl*2/3 {
		p.selfStop(id, err.Error())
		return 0
	}
	p.livenessMetrics().IncStoreLivenessEvent("renew_failed")
	slog.Warn("store: renewal failed", "holder", id.holder, "err", err)
	return min(p.ttl/6, p.ttl*2/3-elapsed)
}

// selfStop ends id: its Holds are cancelled with ErrProcessStopped and
// Acquire refuses, and once they are all done a new identity registers.
func (p *process) selfStop(id *ident, why string) {
	p.mu.Lock()
	if p.cur != id || p.retired {
		p.mu.Unlock()
		return
	}
	p.registered = false
	p.prev, p.cur = id.holder, newIdent(p.life, p.boot)
	if len(id.held) > 0 {
		p.old = id
	}
	p.mu.Unlock()
	p.livenessMetrics().IncStoreLivenessEvent("self_stopped")
	slog.Error("store: process stopped", "holder", id.holder, "why", why)
	id.cancel(store.ErrProcessStopped)
}

// register registers the current identity and reads the live peers, whose
// expiry the timer watches from then on; it returns the wait until the
// timer's first run. After a self-stop it deletes the stopped identity's
// row in the same Tx, publishes the liveness Hint so other processes
// re-read the live holders at once, and sends this process a Resync:
// readers re-subscribe under the new holder and the claim loop takes the
// stopped identity's keys back.
func (p *process) register(ctx context.Context) (time.Duration, error) {
	p.regMu.Lock()
	defer p.regMu.Unlock()
	p.mu.Lock()
	if p.retired {
		p.mu.Unlock()
		return time.Hour, nil
	}
	cur, prev := p.cur, p.prev
	p.mu.Unlock()
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(cur.ctx, cancel)
	defer stop()
	at := time.Now().Round(0)
	var peers []string
	var first time.Duration
	err := p.run(rctx, func(t *tx) error {
		if err := p.repo.Register(t, cur.holder, p.ttl); err != nil {
			return err
		}
		if prev != "" {
			t.hints = append(t.hints, store.Hint{Topic: store.LivenessTopic})
			if err := p.repo.Delete(t, prev); err != nil {
				return err
			}
		}
		var err error
		peers, first, err = p.repo.Peers(t, cur.holder)
		return err
	})
	if err != nil {
		return 0, err
	}
	p.mu.Lock()
	retired := p.retired
	if p.cur == cur && !retired {
		p.registered, p.prev = true, ""
	}
	p.mu.Unlock()
	if retired {
		return time.Hour, nil
	}
	p.renewed = at
	p.pendingResync = false
	if p.see(peers) || prev != "" {
		p.bus.Resync()
	}
	return p.next(first), nil
}

// run is one plain Tx of the process, bounded by TTL/3 so a hung renewal
// cannot run past the self-stop threshold; it publishes its Hints after
// commit.
func (p *process) run(ctx context.Context, fn func(t *tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, min(p.maxTx, p.ttl/3))
	defer cancel()
	ctx = context.WithValue(ctx, txMark{}, true)
	etx, err := p.engine.Begin(ctx)
	if err != nil {
		return err
	}
	t := &tx{ctx: ctx, engine: p.engine.Engine(), etx: etx}
	if err := runTx(ctx, t, func(context.Context, store.Tx) error { return fn(t) }); err != nil {
		return err
	}
	if err := etx.Commit(); err != nil {
		return err
	}
	if len(t.hints) > 0 {
		p.bus.Publish(t.hints)
	}
	return nil
}
