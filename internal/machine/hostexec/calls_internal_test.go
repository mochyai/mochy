//go:build darwin || linux || windows

package hostexec

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/machine/proto"
)

// Ack clears acknowledged slots from the backing array immediately and drops
// the slice reference once every chunk is acked, so finished calls retained
// in e.calls for keepDone dedup do not pin multi-chunk reply buffers.
func TestAckClearsAndReleasesUnacked(t *testing.T) {
	x, err := New(Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)

	const id = "call-ack-clear"
	x.Attach(1, proto.Current, func(proto.Chunk) {})
	x.mu.Lock()
	x.calls[id] = &call{id: id, cancel: func() {}}
	x.mu.Unlock()

	body := bytes.Repeat([]byte("x"), 3*chunkBytes+17)
	x.endCall(id, body, proto.End{Outcome: proto.OutcomeCompleted})

	x.mu.Lock()
	cl := x.calls[id]
	backing := cl.unacked
	total := len(backing)
	x.mu.Unlock()
	if total != 4 {
		t.Fatalf("unacked chunks = %d, want 4", total)
	}

	// Partial ack clears the acknowledged slots in the backing array.
	x.Ack(1, proto.Ack{ID: id, Seq: 2})
	x.mu.Lock()
	rem := len(cl.unacked)
	cleared0 := backing[0].Data == nil && backing[0].End == nil && backing[0].Seq == 0
	cleared1 := backing[1].Data == nil && backing[1].End == nil && backing[1].Seq == 0
	kept2 := len(cl.unacked) > 0 && cl.unacked[0].Seq == 3 && len(cl.unacked[0].Data) == chunkBytes
	x.mu.Unlock()
	if rem != 2 || !cleared0 || !cleared1 || !kept2 {
		t.Fatalf("after partial ack: rem=%d cleared0=%v cleared1=%v kept2=%v", rem, cleared0, cleared1, kept2)
	}

	// Full ack clears the rest and nils cl.unacked while keeping the call entry.
	x.Ack(1, proto.Ack{ID: id, Seq: int64(total)})
	x.mu.Lock()
	stillTracked := x.calls[id] == cl
	unackedNil := cl.unacked == nil && cap(cl.unacked) == 0
	allCleared := true
	for _, ch := range backing {
		if ch.Data != nil || ch.End != nil || ch.Seq != 0 {
			allCleared = false
			break
		}
	}
	x.mu.Unlock()
	if !stillTracked || !unackedNil || !allCleared {
		t.Fatalf("after full ack: tracked=%v unackedNil=%v allCleared=%v", stillTracked, unackedNil, allCleared)
	}
}

// A panic inside a call goroutine is recovered into OutcomeFailed rather than
// crashing the host process.
func TestRunRecoversPanicIntoFailedEnd(t *testing.T) {
	x, err := New(Config{Dir: t.TempDir(), BootID: "boot", Shell: "/bin/sh"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)

	const panicOp = "test.panic"
	handlers[panicOp] = func(*Executor, context.Context, []byte) (any, error) {
		panic("boom-in-handler")
	}
	t.Cleanup(func() { delete(handlers, panicOp) })

	done := make(chan proto.Chunk, 4)
	x.Attach(1, proto.Current, func(ch proto.Chunk) {
		done <- ch
	})
	x.Call(proto.Call{ID: "c-panic", Kind: panicOp, TimeoutMS: 5000})

	ch := <-done
	if ch.End == nil || ch.End.Outcome != proto.OutcomeFailed || !strings.Contains(ch.End.Detail, "boom-in-handler") {
		t.Fatalf("panic end = %+v, want OutcomeFailed naming panic", ch.End)
	}
}
