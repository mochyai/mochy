package app_test

import (
	"context"
	"testing"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
)

type ctxKey struct{}

// A reclaim is queued with the use case's ctx, in its tx.
func TestReclaimQueuedWithCallersCtx(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		f.ctx = context.WithValue(f.ctx, ctxKey{}, "caller")
		up, err := f.begin(user, domain.UseEntry, declOf("hello"), "docs/a.txt")
		if err != nil {
			t.Fatal(err)
		}
		if _, ok := f.reclaim(up.ID, app.StagePending); !ok {
			t.Fatal("no pending reclaim queued")
		}
		if len(f.work.got) != 1 || f.work.got[0].Value(ctxKey{}) != "caller" {
			t.Fatalf("reclaim queued with %v", f.work.got)
		}
	})
}
