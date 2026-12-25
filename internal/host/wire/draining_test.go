package wire

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/app"
	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// Process draining state is reported as active only once the process enters
// Draining or Stopped; while Booting it is not draining. After rt.Drain closes
// the drain signal, late /api/ requests are aborted with http.ErrAbortHandler.
func TestProcessDrainsOnlyAfterStop(t *testing.T) {
	t.Parallel()
	db, err := sqlite.Open(t.Context(), matrix.Storage(t, store.EngineSQLite, Migrations()), Migrations())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Error(err)
		}
	})
	plan := testPlan(t, hostdomain.BinaryServer, hostdomain.FormSingle, "")
	for _, c := range []struct {
		state    hostdomain.State
		draining bool
	}{
		{hostdomain.StateBooting, false},
		{hostdomain.StateDraining, true},
		{hostdomain.StateStopped, true},
	} {
		var metricsH http.Handler
		asm := New(catalog(nil), nil, &keyStore{}, Options{
			OnMetrics: func(h http.Handler) { metricsH = h },
		})
		ready := func() app.Readiness { return app.Readiness{State: string(c.state)} }
		rt, err := asm.Assemble(t.Context(), plan, db, ready)
		if err != nil {
			t.Fatalf("%s: Assemble: %v", c.state, err)
		}
		rec := httptest.NewRecorder()
		metricsH.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
		want := "mochy_process_draining 0"
		if c.draining {
			want = "mochy_process_draining 1"
		}
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("%s: metrics missing %q", c.state, want)
		}
		stop(t, rt)
		var recovered any
		func() {
			defer func() { recovered = recover() }()
			req := httptest.NewRequest(http.MethodGet, "/api/runs/active", nil)
			req.Header.Set("Authorization", "Bearer "+testToken)
			rt.Handler().ServeHTTP(httptest.NewRecorder(), req)
		}()
		if recovered != http.ErrAbortHandler {
			t.Errorf("%s: request after Drain recovered %v, want http.ErrAbortHandler", c.state, recovered)
		}
	}
}
