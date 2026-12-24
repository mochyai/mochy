package matrix

import (
	"context"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
)

// TestSubscribe: once Subscribe returns, a Hint committed on a subscribed
// topic reaches the channel, whichever topics it was asked for; the
// channel closes when its ctx ends.
func TestSubscribe(t *testing.T) {
	t.Parallel()
	Run(t, suite, func(t *testing.T, db store.DB) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		ch := storetest.Subscribe(t, ctx, db, "a", "b")
		for _, topic := range []string{"b", "a"} {
			err := db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
				return db.Hints().Publish(tx, topic, []byte("x"))
			})
			if err != nil {
				t.Fatalf("publish %s: %v", topic, err)
			}
			if !heard(ch, topic) {
				t.Fatalf("the Hint on %s never arrived", topic)
			}
		}
		cancel()
		if !drained(ch) {
			t.Fatal("the channel stayed open after its ctx ended")
		}
	})
}

// heard waits up to 10s for a Hint on topic, skipping late probes.
func heard(ch <-chan store.Hint, topic string) bool {
	timeout := time.After(10 * time.Second)
	for {
		select {
		case h, ok := <-ch:
			if !ok {
				return false
			}
			if h.Topic == topic {
				return true
			}
		case <-timeout:
			return false
		}
	}
}

// drained reports whether ch closes within 10s.
func drained(ch <-chan store.Hint) bool {
	timeout := time.After(10 * time.Second)
	for {
		select {
		case _, ok := <-ch:
			if !ok {
				return true
			}
		case <-timeout:
			return false
		}
	}
}
