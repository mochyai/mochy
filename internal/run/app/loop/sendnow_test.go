package loop

import (
	"testing"
)

func closed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

// A send-now moves the batch in progress of its run, once; outside a batch,
// a later batch and another run's batch are untouched (old
// TestSendNowEndsOnlyItsBatch).
func TestSendNowEndsOnlyItsBatch(t *testing.T) {
	t.Parallel()
	b := NewBatches()
	b.sendNow("r1") // no batch yet: nothing to move, nothing remembered
	first := b.begin("r1")
	other := b.begin("r2")
	if closed(first) {
		t.Fatal("a send-now before the batch moved it")
	}
	b.sendNow("r1")
	b.sendNow("r1")
	if !closed(first) || closed(other) {
		t.Fatalf("send-now moved r1 %t, r2 %t; want only r1", closed(first), closed(other))
	}
	b.end("r1")
	next := b.begin("r1")
	if closed(next) {
		t.Fatal("an earlier batch's send-now moved a later one")
	}
	b.end("r1")
	b.sendNow("r1")
	if closed(next) {
		t.Fatal("a send-now after the batch ended moved it")
	}
}
