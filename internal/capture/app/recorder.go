package app

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// recorderLimits bound memory and how long a sealed call is retried. Tests
// shrink them.
type recorderLimits struct {
	budget    int64         // body bytes of calls in progress or not yet written
	retryMin  time.Duration // backoff of a failed write...
	retryMax  time.Duration
	retryFor  time.Duration // ...until the call is dropped
	closeWait time.Duration // how long Close waits for pending writes
}

var defaultLimits = recorderLimits{
	budget: 128 << 20, retryMin: time.Second, retryMax: time.Minute, retryFor: 10 * time.Minute, closeWait: 10 * time.Second,
}

// putTimeout bounds one write attempt.
const putTimeout = 30 * time.Second

// Recorder records each model call (one Send) in memory and, once it
// sealed, writes it by its own goroutine as one server recording, judged
// event by event against the consent ledger. Nothing is spooled: the
// process keeps no state another must recover, and a crash loses the calls
// in progress or not yet written.
type Recorder struct {
	store   RecordingStore
	ledgers ConsentRepo
	consent *ConsentCache
	clock   kernel.Clock
	limits  recorderLimits

	used      atomic.Int64 // reserved body bytes
	truncated atomic.Int64 // calls cut short by the budget
	skipped   atomic.Int64 // calls passed through unrecorded by the budget

	mu      sync.Mutex // closing vs writers.Add
	closing bool
	writers sync.WaitGroup

	ctx       context.Context // cancelled once Close stops waiting
	cancel    context.CancelFunc
	stop      chan struct{} // closed by Close: no more retries
	closeOnce sync.Once
}

// NewRecorder writes to store, judging by the ledgers in ledgers and
// pruning by consent.
func NewRecorder(store RecordingStore, ledgers ConsentRepo, consent *ConsentCache, clock kernel.Clock) *Recorder {
	return newRecorder(store, ledgers, consent, clock, defaultLimits)
}

func newRecorder(store RecordingStore, ledgers ConsentRepo, consent *ConsentCache, clock kernel.Clock, limits recorderLimits) *Recorder {
	clock = clockOrWall(clock)
	ctx, cancel := context.WithCancel(context.Background())
	return &Recorder{store: store, ledgers: ledgers, consent: consent, clock: clock, limits: limits,
		ctx: ctx, cancel: cancel, stop: make(chan struct{})}
}

// admitCall reports whether a new call of owner may be recorded: its
// consent is not known to be off and the budget is not used up. The
// owner's first load is awaited (bounded), so the first call of an owner
// who opted out is not recorded; later calls read only the cache.
func (r *Recorder) admitCall(ctx context.Context, owner kernel.OwnerID) bool {
	wait, cancel := context.WithTimeout(ctx, consentReadLimit)
	r.consent.Await(wait, owner)
	cancel()
	if r.consent.Refused(owner) {
		return false
	}
	if r.used.Load() >= r.limits.budget {
		slog.WarnContext(ctx, "capture: recording budget used up; model call not recorded", "skipped", r.skipped.Add(1))
		return false
	}
	return true
}

func (r *Recorder) reserve(n int64) bool {
	if r.used.Add(n) > r.limits.budget {
		r.used.Add(-n)
		return false
	}
	return true
}

func (r *Recorder) release(n int64) { r.used.Add(-n) }

func (r *Recorder) noteTruncated(c *call) {
	slog.Warn("capture: recording budget used up; model call truncated", "recording", c.recordingID, "truncated", r.truncated.Add(1))
}

// write stores a sealed call in the background; calls never wait on each
// other.
func (r *Recorder) write(c *call) {
	r.mu.Lock()
	if r.closing {
		r.mu.Unlock()
		r.release(c.reserved)
		slog.Warn("capture: recording call sealed after shutdown dropped", "recording", c.recordingID)
		return
	}
	r.writers.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.writers.Done()
		defer r.release(c.reserved)
		r.persist(c)
	}()
}

// persist retries a failed write with backoff until retryFor or shutdown,
// then drops the call and says so.
func (r *Recorder) persist(c *call) {
	deadline := r.clock.Now().Add(r.limits.retryFor)
	backoff := r.limits.retryMin
	for {
		err := r.put(c)
		if err == nil {
			return
		}
		if r.clock.Now().Add(backoff).After(deadline) {
			slog.Error("capture: recording call dropped: store unavailable", "recording", c.recordingID, "err", err)
			return
		}
		slog.Warn("capture: recording call write failed; retrying", "recording", c.recordingID, "retry_in", backoff, "err", err)
		t := r.clock.NewTimer(backoff)
		select {
		case <-r.stop:
			t.Stop()
			slog.Error("capture: recording call dropped at shutdown", "recording", c.recordingID, "err", err)
			return
		case <-t.C():
		}
		backoff = min(backoff*2, r.limits.retryMax)
	}
}

// put judges the call's events against the ledger and stores what is
// admitted as one recording; nothing is stored when nothing is admitted.
func (r *Recorder) put(c *call) error {
	ctx, cancel := context.WithTimeout(r.ctx, putTimeout)
	defer cancel()
	ledger, _, err := r.ledgers.Get(ctx, kernel.OwnerID(c.id.UserID))
	if err != nil {
		return fmt.Errorf("consent ledger unavailable: %w", err)
	}
	kept, dropped := domain.AdmitServer(c.events, ledger)
	if len(kept) == 0 {
		return nil
	}
	rec := domain.Summarize(c.recordingID, domain.SourceServer, kept)
	rec.StartedAt = c.start.UTC()
	rec.DurationMS = kept[len(kept)-1].At.Sub(c.start).Milliseconds()
	if dropped {
		rec.MarkIncomplete(domain.IncompleteOutsideConsent)
	}
	return r.store.Put(ctx, rec, domain.RedactEvents(kept))
}

// Close stops retries and waits up to closeWait for pending writes; then
// writes still running are cancelled. Calls sealed afterwards are dropped.
func (r *Recorder) Close() error {
	r.closeOnce.Do(func() {
		r.mu.Lock()
		r.closing = true
		r.mu.Unlock()
		close(r.stop)
		done := make(chan struct{})
		go func() { r.writers.Wait(); close(done) }()
		t := r.clock.NewTimer(r.limits.closeWait)
		select {
		case <-done:
		case <-t.C():
			slog.Warn("capture: recording writes cancelled at shutdown")
		}
		t.Stop()
		r.cancel()
	})
	return nil
}
