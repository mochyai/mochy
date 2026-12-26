package loop

import (
	"context"
	"sync"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// SendNowTopic is the Hint a committed send-now publishes, with the run's
// root execution id as payload: the process whose attempt drives that run
// moves the tool batch in progress to the background.
const SendNowTopic = "run.send_now"

// batchKey identifies one attempt generation's open tool batch so an earlier
// generation's deferred endBatch never removes a newer generation's channel.
type batchKey struct {
	exec kernel.ExecID
	gen  int64
}

// Batches are this process's tool batches in progress, by (run execution, gen).
// A batch opens once a round's calls are committed and closes when the
// next model call begins; a send-now in between closes its channel, so
// every call of the batch, one still starting included, goes to the
// background, and a send-now outside a batch moves nothing. A peer's
// send-now arrives as a SendNowTopic Hint and this process's own the same
// way, after its commit. A lost Hint (a Resync) moves nothing: the message
// still reaches the model at the next boundary.
type Batches struct {
	mu   sync.Mutex
	open map[batchKey]chan struct{}
}

// Subscriber is the part of store.Hints send-now listens with.
type Subscriber interface {
	Subscribe(ctx context.Context, topics ...string) <-chan store.Hint
}

var _ Subscriber = store.Hints(nil)

// NewBatches returns an empty registry.
func NewBatches() *Batches { return &Batches{open: map[batchKey]chan struct{}{}} }

// Start subscribes to SendNowTopic before it returns, then serves it until
// ctx ends.
func (b *Batches) Start(ctx context.Context, hints Subscriber) {
	in := hints.Subscribe(ctx, SendNowTopic)
	go func() {
		for h := range in {
			if !h.IsResync() {
				b.sendNow(kernel.ExecID(h.Payload))
			}
		}
	}()
}

// begin opens (run, gen)'s batch and returns the channel its calls go to the
// background on.
func (b *Batches) begin(run kernel.ExecID, gen int64) <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch := make(chan struct{})
	b.open[batchKey{exec: run, gen: gen}] = ch
	return ch
}

// end closes (run, gen)'s batch: a later send-now moves none of its calls,
// and an older generation's deferred end never removes a newer generation's.
func (b *Batches) end(run kernel.ExecID, gen int64) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.open, batchKey{exec: run, gen: gen})
}

// sendNow moves run's open batch(es) in progress, once.
func (b *Batches) sendNow(run kernel.ExecID) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for k, ch := range b.open {
		if k.exec == run {
			close(ch)
			delete(b.open, k)
		}
	}
}

// endBatch closes the attempt's tool batch, if one is open.
func (a *attempt) endBatch() {
	a.mu.Lock()
	open := a.sendNow != nil
	a.sendNow = nil
	a.declared = nil
	a.mu.Unlock()
	if open {
		a.d.batches.end(a.spec.Exec, a.spec.Lease.Gen)
	}
}
