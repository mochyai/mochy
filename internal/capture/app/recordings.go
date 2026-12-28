package app

import (
	"context"
	"io"
	"time"

	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
)

// Recordings are the admin's list, bundle and annotation of every owner's
// recordings. Each call is identity.ErrNotAdmin, with nothing read, for a
// caller who is not an admin.
type Recordings struct{ Store RecordingStore }

func (r Recordings) List(ctx context.Context, q domain.CaptureQuery) ([]domain.Capture, *domain.CaptureCursor, error) {
	if err := identity.RequireAdmin(ctx); err != nil {
		return nil, nil, err
	}
	return r.Store.List(ctx, q)
}

// Bundle opens the stored gzip bundle as it is; domain.ErrCaptureNotFound
// when there is none.
func (r Recordings) Bundle(ctx context.Context, id string) (io.ReadCloser, error) {
	if err := identity.RequireAdmin(ctx); err != nil {
		return nil, err
	}
	return r.Store.Bundle(ctx, id)
}

// Annotate sets the admin's labels; domain.ErrCaptureNotFound for an
// unknown id.
func (r Recordings) Annotate(ctx context.Context, id, name, notes string, regression bool) error {
	if err := identity.RequireAdmin(ctx); err != nil {
		return err
	}
	return r.Store.Annotate(ctx, id, kernel.SanitizeText(name), kernel.SanitizeText(notes), regression)
}

// Retention deletes every recording that started more than Keep ago.
type Retention struct {
	Store RecordingStore
	Clock kernel.Clock
	Keep  time.Duration
}

// Sweep is one pass; it is idempotent, so processes need no coordination.
func (r Retention) Sweep(ctx context.Context) error {
	return r.Store.Sweep(ctx, clockOrWall(r.Clock).Now().Add(-r.Keep))
}
