package app_test

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
)

// countingDefaults counts the marker reads of a DefaultsRepo.
type countingDefaults struct {
	app.DefaultsRepo
	reads atomic.Int64
}

func (c *countingDefaults) Materialized(ctx context.Context, o kernel.OwnerID) (bool, error) {
	c.reads.Add(1)
	return c.DefaultsRepo.Materialized(ctx, o)
}

// The marker is never removed, so once an owner's defaults are seen
// materialised, Ensure does not read the marker again.
func TestEnsureReadsMarkerOnce(t *testing.T) {
	t.Parallel()
	runCompat(t, defaultsCfg(), func(t *testing.T, e *compatEnv) {
		repo := &countingDefaults{DefaultsRepo: modelsql.NewSettings(e.db)}
		d := app.NewDefaults(defaultsCfg().defaults, repo)
		o := newOwner()
		for range 3 {
			if err := d.Ensure(t.Context(), o); err != nil {
				t.Fatal(err)
			}
		}
		if n := repo.reads.Load(); n != 1 {
			t.Fatalf("3 Ensures read the marker %d times, want 1", n)
		}
		if m := count(t, e.db, "model_catalog", o); m != 2 {
			t.Fatalf("materialised %d models, want 2", m)
		}
		// Another owner still gets its own copy.
		other := newOwner()
		if err := d.Ensure(t.Context(), other); err != nil {
			t.Fatal(err)
		}
		if m := count(t, e.db, "model_catalog", other); m != 2 {
			t.Fatalf("second owner has %d models, want 2", m)
		}
	})
}
