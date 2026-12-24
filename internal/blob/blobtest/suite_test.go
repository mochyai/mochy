package blobtest

import (
	"context"
	"errors"
	"io"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
)

func TestRunMemStore(t *testing.T) {
	t.Parallel()
	RunParallel(t, func(t *testing.T) Subject {
		m := NewMem(t)
		return Subject{Store: m, AckLost: ackLost{m}, Client: m.Client(), OwnHandler: true, CreateOnly: true}
	})
}

var errAckLost = errors.New("connection reset after commit")

// ackLost commits every Put to the wrapped store, then reports a lost reply.
type ackLost struct{ *Mem }

func (a ackLost) Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error) {
	if _, err := a.Mem.Put(ctx, key, r, o); err != nil {
		return blob.Info{}, err
	}
	return blob.Info{}, errAckLost
}
