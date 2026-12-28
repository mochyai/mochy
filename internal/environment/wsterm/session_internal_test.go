package wsterm

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
)

type floodTerminal struct {
	closed chan struct{}
}

func (f *floodTerminal) Read(p []byte) (int, error) {
	select {
	case <-f.closed:
		return 0, context.Canceled
	default:
		for i := range p {
			p[i] = 'x'
		}
		return len(p), nil
	}
}

func (f *floodTerminal) Write(p []byte) (int, error)                  { return len(p), nil }
func (f *floodTerminal) Resize(context.Context, uint16, uint16) error { return nil }
func (f *floodTerminal) Waiter() execenv.TerminalWaiter               { return nil }
func (f *floodTerminal) Close() error {
	select {
	case <-f.closed:
	default:
		close(f.closed)
	}
	return nil
}

// A genuinely wedged client that stops draining the output channel times out
// with output_backpressure after backpressureTimeout.
func TestReadOutputTimesOutOnWedgedClient(t *testing.T) {
	t.Parallel()
	h := &handler{
		clk:                 wallclock.Clock{},
		log:                 slog.New(slog.DiscardHandler),
		backpressureTimeout: 50 * time.Millisecond,
	}
	term := &floodTerminal{closed: make(chan struct{})}
	defer term.Close()

	output := make(chan []byte, 2)
	events := make(chan event, terminalEventsQueue)
	var last atomic.Int64
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		h.readOutput(ctx, term, output, events, &last)
	}()

	select {
	case ev := <-events:
		if ev.kind != "error" || ev.code != "output_backpressure" {
			t.Fatalf("event = %+v, want output_backpressure error", ev)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("readOutput did not time out on wedged client")
	}
	<-done
}
