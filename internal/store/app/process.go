package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// ident is one process identity: the holder its liveness row names, the
// ctx its Holds derive from and the keys in use under it.
type ident struct {
	holder string
	ctx    context.Context
	cancel context.CancelCauseFunc
	held   map[string]int
}

// newIdent makes an identity whose holder starts with boot.
func newIdent(parent context.Context, boot string) *ident {
	ctx, cancel := context.WithCancelCause(parent)
	return &ident{holder: boot + "p" + kernel.RandomHex(8), ctx: ctx, cancel: cancel, held: map[string]int{}}
}

// process implements store.Process: the identity of one DB handle, its
// Hold register and the one timer that renews, reconciles and self-stops
// (renew.go).
type process struct {
	engine  Engine
	repo    ProcessRepo
	bus     HintBus
	ttl     time.Duration
	maxTx   time.Duration
	boot    string
	metrics *atomic.Pointer[obs.Metrics]

	life   context.Context
	end    context.CancelCauseFunc
	kick   chan struct{}
	quit   chan struct{}
	exited chan struct{}
	once   sync.Once
	// renewed is the last confirmed renewal; peers the other live holders
	// it read; pendingResync remembers a renewal that attempted Let but
	// exited with an ambiguous error (e.g. ErrCommitUnknown) so the next
	// confirmed renewal still publishes Resync even when Owned no longer
	// lists the key. Only the timer touches them.
	renewed       time.Time
	peers         map[string]bool
	pendingResync bool

	// regMu serializes register and Retire DB transactions so Retire never
	// returns before an in-flight register finishes (which could otherwise
	// insert a live row after Retire ran). Always acquire regMu before mu.
	regMu sync.Mutex
	mu    sync.Mutex
	cur   *ident
	// registered: cur has a liveness row. False after a self-stop until
	// the stopped identity's keys are all done and cur is registered.
	registered bool
	retired    bool
	// alone: no other live row when the first identity registered.
	alone bool
	// old is a stopped identity whose Holds are not all done yet; prev is
	// the holder whose row the re-registration deletes.
	old  *ident
	prev string
}

func newProcess(e Engine, repo ProcessRepo, bus HintBus, cfg Config, metrics *atomic.Pointer[obs.Metrics]) *process {
	life, end := context.WithCancelCause(context.Background())
	return &process{
		engine: e, repo: repo, bus: bus, ttl: cfg.LivenessTTL, maxTx: cfg.MaxTxDuration, boot: cfg.Boot,
		metrics: metrics,
		life:    life, end: end, kick: make(chan struct{}, 1), quit: make(chan struct{}), exited: make(chan struct{}),
		cur: newIdent(life, cfg.Boot),
	}
}

func (p *process) livenessMetrics() *obs.Metrics {
	if p.metrics == nil {
		return nil
	}
	return p.metrics.Load()
}

func (p *process) Holder() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.cur.holder
}

// Hold registers key under the current identity. done also cancels held,
// so a holder does not use held after done.
func (p *process) Hold(ctx context.Context, key string) (context.Context, func()) {
	p.mu.Lock()
	id := p.cur
	id.held[key]++
	p.mu.Unlock()
	held, cancel := context.WithCancelCause(ctx)
	stop := context.AfterFunc(id.ctx, func() { cancel(context.Cause(id.ctx)) })
	return held, sync.OnceFunc(func() {
		stop()
		cancel(context.Canceled)
		p.release(id, key)
	})
}

func (p *process) release(id *ident, key string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if id.held[key]--; id.held[key] <= 0 {
		delete(id.held, key)
	}
	if id == p.old && len(id.held) == 0 {
		p.old = nil
		p.poke()
	}
}

// Alive is false while no identity is registered: after a self-stop until
// the re-registration, and after Retire.
func (p *process) Alive() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.registered
}

func (p *process) StartedAlone() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.alone
}

// poke wakes the timer without blocking.
func (p *process) poke() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

// acquirer is the holder an Acquire of key runs as.
func (p *process) acquirer(key string) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case !p.registered:
		return "", store.ErrProcessStopped
	case p.cur.held[key] == 0:
		return "", store.ErrUnregistered
	}
	return p.cur.holder, nil
}

// inUse reports whether key is held under id.
func (p *process) inUse(id *ident, key string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return id.held[key] > 0
}

// halt is closed when the current identity ends, and already closed while
// none is registered (after a self-stop or Retire): InTx stops redoing.
func (p *process) halt() <-chan struct{} {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.registered {
		return closedCh
	}
	return p.cur.ctx.Done()
}

var closedCh = func() chan struct{} { c := make(chan struct{}); close(c); return c }()

func (p *process) Live(s store.Snapshot) ([]string, time.Time, error) {
	return p.repo.Live(query.Of(s))
}

// Retire ends the identity and marks its row (and a stopped one's still
// draining) dead, then publishes the liveness Hint.
func (p *process) Retire(ctx context.Context) error {
	p.mu.Lock()
	p.retired, p.registered = true, false
	cur, prev := p.cur, p.prev
	p.mu.Unlock()
	cur.cancel(store.ErrProcessStopped)
	p.regMu.Lock()
	defer p.regMu.Unlock()
	return p.run(ctx, func(t *tx) error {
		for _, h := range []string{cur.holder, prev} {
			if h == "" {
				continue
			}
			if err := p.repo.Retire(t, h); err != nil {
				return err
			}
		}
		t.hints = append(t.hints, store.Hint{Topic: store.LivenessTopic})
		return nil
	})
}

// ExpireOtherBoots marks dead every liveness row not of this boot (holders
// not starting with Config.Boot), so the keys of an earlier boot can be
// taken at once. Only a provider that knows no other process can be alive
// calls it: SQLite, under the state-directory lock. Those rows were never
// another live process, so the process started alone.
func (d *DB) ExpireOtherBoots(ctx context.Context) error {
	p := d.proc
	if p.boot == "" {
		return errors.New("store: ExpireOtherBoots without a Boot prefix")
	}
	var n int64
	err := p.run(ctx, func(t *tx) (err error) {
		n, err = p.repo.ExpireAllBut(t, p.boot)
		return err
	})
	if err != nil {
		return fmt.Errorf("store: expire the rows of earlier boots: %w", err)
	}
	p.mu.Lock()
	p.alone = true
	p.mu.Unlock()
	if n > 0 {
		// The timer re-reads the peers at once, sees these gone and sends
		// the Resync.
		slog.Info("store: took over the processes of an earlier boot", "rows", n)
		p.poke()
	}
	return nil
}

// close stops the timer and ends every identity, leaving the rows to
// expire as after a crash. Cancelling life before waiting on exited wakes
// any in-flight renewal or re-registration at once.
func (p *process) close() {
	p.once.Do(func() {
		close(p.quit)
		p.end(store.ErrProcessStopped)
		<-p.exited
	})
}
