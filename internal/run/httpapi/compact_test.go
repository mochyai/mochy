package httpapi_test

import (
	"net/http"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestCompactBranchRoute(t *testing.T) {
	t.Parallel()
	matrix.Run(t, richMigrations(), func(t *testing.T, db store.DB) {
		s := newRichServer(t, db, true)

		// b2 has only a single user node -> no completed turn to compact -> 409 nothing_to_compact.
		empty := s.do(t, "POST", "/branches/b2/compact", "o1", `{"key":"cmp-empty"}`)
		if empty.Code != http.StatusConflict || empty.Body["error"] != "nothing_to_compact" {
			t.Fatalf("compact b2 = %d %v, want 409 nothing_to_compact", empty.Code, empty.Body)
		}

		// Pure-image model rejects manual compaction with 400 compaction_unsupported.
		pure := s.do(t, "POST", "/branches/b1/compact", "o1",
			`{"key":"cmp-img","agent":{"model":"`+pureImageModel+`"}}`)
		if pure.Code != http.StatusBadRequest || pure.Body["error"] != "compaction_unsupported" {
			t.Fatalf("compact pure-image = %d %v, want 400 compaction_unsupported", pure.Code, pure.Body)
		}

		// b1 has [user n1, assistant n2] -> 202 Accepted with a KindCompact run.
		ok := s.do(t, "POST", "/branches/b1/compact", "o1", `{"key":"cmp-1"}`)
		if ok.Code != http.StatusAccepted {
			t.Fatalf("compact b1 = %d %v, want 202", ok.Code, ok.Body)
		}
		runID := kernel.RunID(ok.Body["run"].(string))
		rec, err := s.w.runs.Get(t.Context(), runID)
		if err != nil {
			t.Fatal(err)
		}
		if rec.Kind != domain.KindCompact {
			t.Fatalf("run kind = %q, want %q", rec.Kind, domain.KindCompact)
		}

		// Same key replays idempotently.
		replay := s.do(t, "POST", "/branches/b1/compact", "o1", `{"key":"cmp-1"}`)
		if replay.Code != http.StatusAccepted || replay.Body["replayed"] != true || replay.Body["run"] != string(runID) {
			t.Fatalf("compact replay = %d %v, want replayed 202", replay.Code, replay.Body)
		}

		// Another compact request while branch is busy -> 409 RUN_ACTIVE.
		busy := s.do(t, "POST", "/branches/b1/compact", "o1", `{"key":"cmp-2"}`)
		if busy.Code != http.StatusConflict || busy.Body["error"] != "RUN_ACTIVE" {
			t.Fatalf("compact busy = %d %v, want 409 RUN_ACTIVE", busy.Code, busy.Body)
		}

		// Foreign owner -> 403 forbidden.
		foreign := s.do(t, "POST", "/branches/b1/compact", "o2", `{"key":"cmp-foreign"}`)
		if foreign.Code != http.StatusForbidden {
			t.Fatalf("compact foreign = %d %v, want 403", foreign.Code, foreign.Body)
		}
	})
}
