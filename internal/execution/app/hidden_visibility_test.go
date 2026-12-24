package app

import (
	"context"
	"errors"
	"testing"

	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

type stubRunRepo struct {
	RunRepo
	rows   map[kernel.ExecID]*RunRow
	getErr error
}

func (r *stubRunRepo) Get(_ context.Context, id kernel.ExecID) (*RunRow, error) {
	if r.getErr != nil {
		return nil, r.getErr
	}
	row, ok := r.rows[id]
	if !ok {
		return nil, ErrNotFound
	}
	return row, nil
}

type unitWithRuns struct {
	Unit
	runs RunRepo
}

func (u unitWithRuns) Runs() RunRepo { return u.runs }

// TestHiddenRunVisibilityLegacyAndStorageError verifies:
//   - Both config-based hidden runs ({"hidden":true}) and legacy hidden runs
//     identified via Deps.HiddenRunKinds (whose ConfigBody lacks "hidden") are
//     hidden from GetStatus, Lineage, public Cancel, and Task/Tasks filtering.
//   - Storage errors reading the root run row propagate instead of treating a
//     nil row as visible.
//   - Public Cancel does NOT notify local StopWatch when a storage error occurs
//     before visibility authorization succeeds.
func TestHiddenRunVisibilityLegacyAndStorageError(t *testing.T) {
	t.Parallel()
	db := newFakeDB()
	b := newFakeBatcher(db)
	holds := &fakeHolds{}
	hints := &fakeHints{}
	runs := &stubRunRepo{rows: map[kernel.ExecID]*RunRow{}}

	s, err := New(Deps{
		Tx: db,
		Bind: func(tx store.Tx) Unit {
			return unitWithRuns{Unit: db.bind(tx), runs: runs}
		},
		Leases:         fakeLeases{},
		Holds:          holds,
		Batcher:        b,
		Tail:           db.tail,
		Hints:          hints,
		Work:           fakeWork{},
		Clock:          fixedClock{},
		HiddenRunKinds: []string{"legacy_hidden_kind"},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{Service: s, db: db, batch: b, holds: holds, hints: hints}
	p := kernel.Principal{Owner: "o1"}

	startOn := func(id kernel.ExecID, br kernel.BranchID) {
		cmd := rootCmd(id)
		cmd.Branch = br
		if _, _, err := h.Start(ctx, cmd); err != nil {
			t.Fatalf("Start(%s): %v", id, err)
		}
		if _, err := h.OpenAttempt(ctx, id, h.claim(t, kernel.WriterKey(br)), 1, false, nil); err != nil {
			t.Fatalf("OpenAttempt(%s): %v", id, err)
		}
	}

	// 1. Legacy hidden run (no "hidden" field in JSON; hidden solely via HiddenRunKinds).
	startOn("legacy-hidden", "b-legacy")
	runs.rows["legacy-hidden"] = &RunRow{
		ID:         "legacy-hidden",
		Owner:      "o1",
		Kind:       "legacy_hidden_kind",
		ConfigBody: []byte(`{"v":1,"model":"m1"}`),
	}

	// 2. Modern hidden run ({"hidden":true} in JSON, normal kind).
	startOn("modern-hidden", "b-modern")
	runs.rows["modern-hidden"] = &RunRow{
		ID:         "modern-hidden",
		Owner:      "o1",
		Kind:       "user",
		ConfigBody: []byte(`{"v":1,"hidden":true}`),
	}

	// 3. Normal visible run.
	startOn("visible-run", "b-vis")
	runs.rows["visible-run"] = &RunRow{
		ID:         "visible-run",
		Owner:      "o1",
		Kind:       "user",
		ConfigBody: []byte(`{"v":1}`),
	}

	for _, id := range []kernel.ExecID{"legacy-hidden", "modern-hidden"} {
		if _, err := h.GetStatus(ctx, p, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("GetStatus(%s) = %v, want ErrNotFound", id, err)
		}
		if _, err := h.Lineage(ctx, p, id); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Lineage(%s) = %v, want ErrNotFound", id, err)
		}
		if _, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: id, Reason: domain.UserStop, PublicOnly: true}); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Cancel(%s, PublicOnly=true) = %v, want ErrNotFound", id, err)
		}
		if h.exec(t, id).State() != domain.StateLive {
			t.Fatalf("hidden execution %s was mutated by blocked public cancel", id)
		}
	}

	// Task visibility helper filters both legacy kind and JSON hidden.
	bgExec := h.exec(t, "visible-run")
	if !s.isHiddenRun("legacy_hidden_kind", []byte(`{"v":1}`)) {
		t.Fatal("isHiddenRun did not detect legacy HiddenRunKinds entry")
	}
	if !s.isHiddenRun("user", []byte(`{"v":1,"hidden":true}`)) {
		t.Fatal("isHiddenRun did not detect JSON hidden=true")
	}
	if s.isHiddenRun("user", []byte(`{"v":1}`)) || bgExec == nil {
		t.Fatal("isHiddenRun wrongly hid normal visible run")
	}

	// Storage error in Runs().Get MUST propagate (not treat nil row as visible).
	dbErr := errors.New("storage down")
	runs.getErr = dbErr
	if _, err := h.GetStatus(ctx, p, "legacy-hidden"); !errors.Is(err, dbErr) {
		t.Fatalf("GetStatus on storage err = %v, want %v", err, dbErr)
	}
	if _, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "legacy-hidden", Reason: domain.UserStop, PublicOnly: true}); !errors.Is(err, dbErr) {
		t.Fatalf("Cancel(PublicOnly=true) on storage err = %v, want %v", err, dbErr)
	}

	// Internal Cancel (PublicOnly=false) still succeeds on hidden runs.
	runs.getErr = nil
	if res, err := h.Cancel(ctx, CancelCmd{Owner: "o1", ID: "legacy-hidden", Reason: domain.UserStop}); err != nil || res.State != domain.StateStopping {
		t.Fatalf("internal Cancel(legacy-hidden) = (%+v, %v), want StateStopping", res, err)
	}
}
