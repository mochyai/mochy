package data_test

import (
	"fmt"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	"github.com/mochyai/mochy/internal/work/domain"
)

// TestEndRedoneAfterUnknownCommit injects real ErrCommitUnknown faults at
// COMMIT on both SQLite and PostgreSQL: when the commit landed, InTx recognizes
// its own lease release without re-running End's body; when the commit rolled
// back, InTx redoes End cleanly. Either way the attempt ends once.
func TestEndRedoneAfterUnknownCommit(t *testing.T) {
	t.Parallel()
	cf := &storetest.CommitFault{}
	matrix.Run(t, []store.Migrations{workdata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, written := range []bool{true, false} {
			name := "not_written"
			if written {
				name = "written"
			}
			t.Run(name, func(t *testing.T) {
				f := newFx(db)
				id := f.enqueue(t, "job", "p")
				a := f.acquire(t, id, "")
				ctx := cf.Once(t.Context(), fmt.Errorf("%w: connection lost at COMMIT", store.ErrCommitUnknown), written, nil)
				before := cf.Failed()
				state, err := f.st.End(ctx, a.No, a.Lease, succeeded(), f.clock.Now(), specs["job"])
				if err != nil || state != domain.Succeeded {
					t.Fatalf("End redone (written %v) = %v, %v; want Succeeded", written, state, err)
				}
				if cf.Failed() == before {
					t.Fatal("no COMMIT was faulted")
				}
				if _, recs, err := f.st.Get(t.Context(), app.RefID(id)); err != nil || len(recs) != 1 {
					t.Fatalf("attempt log (written %v) = %+v, %v; want one record", written, recs, err)
				}
			})
		}
	}, matrix.Fault(cf))
}
