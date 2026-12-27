package app

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/work/domain"
)

// fakeHints delivers published Hints to matching live subscriptions.
type fakeHints struct {
	mu   sync.Mutex
	subs map[chan store.Hint][]string
}

func newFakeHints() *fakeHints { return &fakeHints{subs: map[chan store.Hint][]string{}} }

func (h *fakeHints) Subscribe(ctx context.Context, topics ...string) <-chan store.Hint {
	ch := make(chan store.Hint, 16)
	h.mu.Lock()
	h.subs[ch] = topics
	h.mu.Unlock()
	go func() {
		<-ctx.Done()
		h.mu.Lock()
		delete(h.subs, ch)
		close(ch)
		h.mu.Unlock()
	}()
	return ch
}

// resync sends a Resync to every subscriber, as the store does.
func (h *fakeHints) resync() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- store.Hint{Topic: store.ResyncTopic}:
		default:
		}
	}
}

// ready sends a ready Hint due at to every subscriber, as a commit does.
func (h *fakeHints) ready(at time.Time) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.subs {
		select {
		case ch <- store.Hint{Topic: TopicReady, Payload: EncodeReady(at)}:
		default:
		}
	}
}

// handlerFunc adapts a function to Handler.
type handlerFunc func(context.Context, AttemptInput) domain.Outcome

func (f handlerFunc) Handle(ctx context.Context, in AttemptInput) domain.Outcome { return f(ctx, in) }

var testStart = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

func testOpts() Options {
	return Options{
		TimeoutGrace: 30 * time.Millisecond, EndTimeout: time.Second,
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func testKindSpec() domain.KindSpec {
	return domain.KindSpec{
		MaxAttempts: 3, Backoff: domain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
		Timeout: time.Hour, Retention: time.Hour,
	}
}

// env wires the use cases against fakes for one kind "k".
type env struct {
	clock *logicalclock.Clock
	kinds *Registry
	items *fakeItems
	hints *fakeHints
}

func newEnv(t *testing.T, h Handler, maxConcurrent int) *env {
	t.Helper()
	e := &env{clock: logicalclock.New(testStart), kinds: NewRegistry(), hints: newFakeHints()}
	if err := e.kinds.Register(KindReg{Name: "k", Spec: testKindSpec(), Handler: h, MaxConcurrent: maxConcurrent}); err != nil {
		t.Fatal(err)
	}
	e.items = newFakeItems(e.kinds.Spec, e.clock)
	return e
}

// queue is the in-Tx commands on the fake; the fake ignores the Tx.
func (e *env) queue() *Queue { return NewQueue(e.items, e.clock) }

func (e *env) process(holder domain.HolderID) *Process {
	return NewProcess(newFakeLive(holder), testOpts())
}

// untake is a test helper giving back a pre-register take.
func (p *Process) untake(kind domain.KindName, id domain.ItemID) {
	p.cancelClaim(kind, id, nil, true)
}

func (e *env) loop(p *Process) ClaimLoop {
	return ClaimLoop{
		Items: e.items, Hints: e.hints, Clock: e.clock, Kinds: e.kinds, Process: p,
		Attempt: RunAttempt{Items: e.items, Clock: e.clock, Process: p},
	}
}

func (e *env) enqueue(t *testing.T, key domain.DedupeKey) domain.ItemID {
	t.Helper()
	id, _, err := e.queue().EnqueueTx(context.Background(), nil, EnqueueReq{Kind: "k", Key: key, Payload: []byte("p")})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

// idle lets d pass on the logical clock the claim loop times Due on and
// on the bubble's own clock, which a wait on a real timer would use, and
// returns once every goroutine in the bubble is blocked again. A loop that
// polls, by either clock, reads during it.
func (e *env) idle(d time.Duration) {
	e.clock.AdvanceTo(e.clock.Now().Add(d))
	<-time.After(d)
	synctest.Wait()
}

// reads is the number of Candidates calls so far.
func (e *env) reads() int {
	e.items.mu.Lock()
	defer e.items.mu.Unlock()
	return e.items.reads
}
