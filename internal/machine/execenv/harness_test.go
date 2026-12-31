//go:build darwin || linux || windows

package execenv_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"iter"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/sealbox"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
)

// clock is the wall clock for the services under test.
type clock struct{}

func (clock) Now() time.Time                        { return time.Now() }
func (clock) NewTimer(d time.Duration) kernel.Timer { return timer{time.NewTimer(d)} }

type timer struct{ t *time.Timer }

func (t timer) C() <-chan time.Time { return t.t.C }
func (t timer) Stop() bool          { return t.t.Stop() }

func testSealBox(t *testing.T) *sealbox.Box {
	t.Helper()
	b, err := sealbox.New(bytes.Repeat([]byte{0x5a}, sealbox.KeySize))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// crashing forwards to the machine service, but a process.start call fails
// after it completed: the caller died before seeing the result.
type crashing struct{ m *app.Service }

var errCrashed = errors.New("harness: caller crashed")

func (c crashing) GetStatus(ctx context.Context, o kernel.OwnerID, id kernel.MachineID) (domain.StatusView, error) {
	return c.m.GetStatus(ctx, o, id)
}

func (c crashing) Defer(ctx context.Context, o kernel.OwnerID, m kernel.MachineID, id domain.CallID, op domain.Op) error {
	return c.m.Defer(ctx, o, m, id, op)
}

func (c crashing) Invoke(ctx context.Context, req app.InvokeRequest) iter.Seq2[domain.BodyChunk, error] {
	if req.Op.Kind != "process.start" {
		return c.m.Invoke(ctx, req)
	}
	return func(yield func(domain.BodyChunk, error) bool) {
		for _, err := range c.m.Invoke(ctx, req) {
			if err != nil {
				yield(domain.BodyChunk{}, err)
				return
			}
		}
		yield(domain.BodyChunk{}, errCrashed)
	}
}

func randHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// sweeper runs what machine/worker runs for a server process: a periodic
// Sweep settles what is due. Hints reach the holder through its link.
func sweeper(ctx context.Context, svc *app.Service) {
	go func() {
		tick := time.NewTicker(200 * time.Millisecond)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				_ = svc.Sweep(ctx)
			}
		}
	}()
}
