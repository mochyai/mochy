package app_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/tool"
)

// Progress written through the Emitter is durable once the attempt ends.
func TestEmitterProgress(t *testing.T) {
	t.Parallel()
	onStores(t, func(t *testing.T, s streams) {
		lease := s.start(t, "x1", domain.KindTool, "root")
		a, err := s.exec.OpenToolStream(t.Context(), "x1", lease)
		if err != nil {
			t.Fatal(err)
		}
		want := tool.Progress{Done: 2, Total: 5}
		if err := app.NewToolExecs(s.exec).Emitter(lease, "x1").Progress("x1", want); err != nil {
			t.Fatal(err)
		}
		if err := s.exec.End(t.Context(), a, domain.Outcome{Status: domain.Completed}, domain.ResultRef{}); err != nil {
			t.Fatal(err)
		}
		if got := s.progress(t, "x1"); len(got) != 1 || got[0] != want {
			t.Fatalf("progress %+v, want [%+v]", got, want)
		}
	})
}

// OpenAttempt opens a new gen under a taken-over lease and reuses a gen
// this process already holds open.
func TestOpenAttempt(t *testing.T) {
	t.Parallel()
	onStores(t, func(t *testing.T, s streams) {
		lease := s.start(t, "x1", domain.KindTool, "root")
		if _, err := s.exec.OpenToolStream(t.Context(), "x1", lease); err != nil {
			t.Fatal(err)
		}
		te := app.NewToolExecs(s.exec)
		next := storetest.TakeOver(t, s.db, lease.Key, false)
		for _, l := range []kernel.LeaseRef{lease, next, next} {
			em, err := te.OpenAttempt(t.Context(), "x1", l)
			if err != nil {
				t.Fatal(err)
			}
			if err := em.Progress("x1", tool.Progress{Done: 1}); err != nil {
				t.Fatal(err)
			}
		}
	})
}
