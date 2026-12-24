package app

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/machine/domain"
)

func TestRelayCancelRequestedEndChunkPreservesCancelledCause(t *testing.T) {
	t.Parallel()

	sentinel := errors.New("first-frame timeout")
	canceled := domain.Cancelled(domain.CancelRequested)

	// Run enough iterations so Go's select exercises the ready chunks branch
	// alongside ctx.Done().
	for range 64 {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(sentinel)
		chunks := make(chan relayChunk, 1)
		chunks <- relayChunk{ch: domain.BodyChunk{Seq: 1, End: &canceled}}

		_, err := relayHead(ctx, chunks, nil)
		if !errors.Is(err, sentinel) {
			t.Fatalf("relayHead err = %v, want %v", err, sentinel)
		}
		var re *domain.RelayError
		if errors.As(err, &re) {
			t.Fatalf("relayHead returned RelayError %+v when ctx was already cancelled", re)
		}
	}

	// Non-CancelRequested outcomes keep their authoritative RelayError even
	// when ctx is cancelled.
	lost := domain.Lost()
	sawLost := false
	for range 64 {
		ctx, cancel := context.WithCancelCause(context.Background())
		cancel(sentinel)
		chunks := make(chan relayChunk, 1)
		chunks <- relayChunk{ch: domain.BodyChunk{Seq: 1, End: &lost}}

		_, err := relayHead(ctx, chunks, nil)
		var re *domain.RelayError
		if errors.As(err, &re) && re.Path && re.Sent {
			sawLost = true
			break
		}
	}
	if !sawLost {
		t.Fatal("relayHead never surfaced authoritative OutcomeLost RelayError")
	}

	// relayBody also preserves context.Cause when CancelRequested races a
	// cancelled caller context instead of turning it into a generic RelayError.
	var svc Service
	var tc atomic.Pointer[error]
	for range 64 {
		ctx, cancel := context.WithCancelCause(context.Background())
		rctx, stop := context.WithCancel(ctx)
		cancel(sentinel)
		chunks := make(chan relayChunk, 1)
		chunks <- relayChunk{ch: domain.BodyChunk{Seq: 2, End: &canceled}}

		var gotErr error
		for _, err := range svc.relayBody(ctx, rctx, stop, "hr-test", &tc, chunks) {
			gotErr = err
		}
		if !errors.Is(gotErr, sentinel) {
			t.Fatalf("relayBody err = %v, want %v", gotErr, sentinel)
		}
		var re *domain.RelayError
		if errors.As(gotErr, &re) {
			t.Fatalf("relayBody returned RelayError %+v when ctx was already cancelled", re)
		}
	}
}
