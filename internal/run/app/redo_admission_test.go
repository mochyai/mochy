package app_test

import (
	"maps"
	"testing"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// A redone admission admitted once: its replay answers with the same run,
// item and branch and writes no row. That it left the rows of a clean
// admission is the "admit ..." cases of TestRedoneWriteLeavesTheRowsOfACleanOne.
func TestAdmissionSurvivesCommitRedo(t *testing.T) {
	t.Parallel()
	for name, prepare := range admissionCalls() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := &storetest.CommitFault{}
			matrix.Run(t, migrations, func(t *testing.T, db store.DB) {
				call := prepare(t, newRig(t, newDepsAs(t, db, nil)))
				failed := f.Failed()
				out, err := call(f.Every(t.Context()))
				if err != nil {
					t.Fatal(err)
				}
				if f.Failed() == failed {
					t.Fatal("no commit was redone")
				}
				after := tableRows(t, db)
				again, err := call(t.Context())
				if err != nil || !again.Replayed || again.Run != out.Run || again.Item != out.Item || again.Branch != out.Branch {
					t.Fatalf("replay %+v, %v; first %+v", again, err, out)
				}
				if got := tableRows(t, db); !maps.Equal(got, after) {
					t.Fatalf("replay changed rows: %v -> %v", after, got)
				}
			}, matrix.Fault(f))
		})
	}
}
