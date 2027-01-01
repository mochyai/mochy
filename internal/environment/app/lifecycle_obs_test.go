//go:build darwin || linux

package app_test

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/fake"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestLifecycleRecordsSandboxOpMetrics(t *testing.T) {
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{environmentdata.Migrations()})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close db: %v", err)
		}
	})

	clk := logicalclock.New(time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC))
	sbBackend := fake.NewBackend(t.TempDir())
	sbBackend.SetDaemonStatus(execenv.DaemonStatus{
		ID:                "daemon-obs",
		IsolationVerified: true,
		StrongIsolation:   true,
		UsesNamedVolumes:  true,
	})
	sbProv := newInvProvisioner(sbBackend.New())
	metrics := obs.NewMetrics(obs.Config{Version: "dev", Form: "cloud", Engine: "sqlite", Now: clk.Now})

	plan := app.SandboxPlan{Provider: fake.ProviderID}
	lc := app.NewLifecycle(app.LifecycleConfig{
		Plan:                       plan,
		DB:                         db,
		Worlds:                     environmentdata.NewWorldsRepo(db),
		ProviderState:              environmentdata.NewProviderStateRepo(db),
		Previews:                   environmentdata.NewPreviewsRepo(db),
		BackfillBranch:             environmentdata.BackfillBranchFocusWorldID,
		Driver:                     sbProv.Driver(),
		Clock:                      clk,
		Metrics:                    metrics,
		DefaultImage:               "debian:bookworm-slim",
		AllowedProfiles:            []domain.Profile{domain.ProfileDefault},
		AllowedTiers:               []domain.CapabilityTier{domain.TierStandard},
		RequireFirewallForIsolated: true,
	})

	var initBuf bytes.Buffer
	metrics.WritePrometheus(&initBuf)
	initOut := initBuf.String()
	for _, want := range []string{
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="create",outcome="ok"} 0`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="create",outcome="error"} 0`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="wake",outcome="ok"} 0`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="wake",outcome="error"} 0`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="preflight",outcome="error"} 0`,
	} {
		if !strings.Contains(initOut, want) {
			t.Fatalf("missing zero-initialized metric %q after NewLifecycle:\n%s", want, initOut)
		}
	}

	alice := kernel.Principal{Owner: "alice"}

	// 1. Create world -> single op="create", outcome="ok" (not double-counted by internal Ensure).
	created, err := lc.CreateUserWorld(t.Context(), alice, app.CreateWorldReq{
		Trust:      domain.TrustPersonal,
		Persistent: true,
	})
	if err != nil {
		t.Fatalf("CreateUserWorld: %v", err)
	}

	// 2. Warm open on already running world must not emit an op="open" metric.
	opened, err := lc.AcquireAndOpen(t.Context(), app.AcquireReq{
		Owner:    alice.Owner,
		WorldID:  created.World.ID,
		Boundary: created.World.Boundary(),
	})
	if err != nil {
		t.Fatalf("AcquireAndOpen warm: %v", err)
	}
	opened.Release()

	// 3. Failed first creation records op="create", outcome="error" and does not
	// emit a spurious op="reclaim" from discardUnprovisioned cleanup.
	sbProv.mu.Lock()
	sbProv.ensureErr = errors.New("image missing")
	sbProv.mu.Unlock()
	if _, err := lc.CreateUserWorld(t.Context(), alice, app.CreateWorldReq{
		Trust:      domain.TrustPersonal,
		Persistent: false,
	}); err == nil {
		t.Fatalf("expected CreateUserWorld failure")
	}
	sbProv.mu.Lock()
	sbProv.ensureErr = nil
	sbProv.mu.Unlock()

	// 4. Sleep -> op="sleep", outcome="ok".
	if _, err := lc.Sleep(t.Context(), alice, created.World.ID, true); err != nil {
		t.Fatalf("Sleep: %v", err)
	}
	// Repeating Sleep on already-stopped world must not record a second sleep op.
	if _, err := lc.Sleep(t.Context(), alice, created.World.ID, true); err != nil {
		t.Fatalf("Sleep idempotent: %v", err)
	}
	// NoWake probe on stopped world must not record a provider op.
	if _, err := lc.AcquireAndOpen(t.Context(), app.AcquireReq{
		Owner:    alice.Owner,
		WorldID:  created.World.ID,
		Boundary: created.World.Boundary(),
		NoWake:   true,
	}); !errors.Is(err, domain.ErrWorldSleeping) {
		t.Fatalf("NoWake err = %v, want ErrWorldSleeping", err)
	}

	// 5. Wake stopped world -> op="wake", outcome="ok".
	if _, err := lc.Wake(t.Context(), alice, created.World.ID); err != nil {
		t.Fatalf("Wake: %v", err)
	}

	// 6. Reclaim failure records op="reclaim", outcome="error"; then success records outcome="ok".
	sbProv.mu.Lock()
	sbProv.destroyErr = errors.New("boom")
	sbProv.mu.Unlock()
	if err := lc.Delete(t.Context(), alice, created.World.ID, true); err == nil {
		t.Fatalf("expected Delete failure")
	}
	sbProv.mu.Lock()
	sbProv.destroyErr = nil
	sbProv.mu.Unlock()
	if err := lc.Delete(t.Context(), alice, created.World.ID, true); err != nil {
		t.Fatalf("Delete: %v", err)
	}

	var buf bytes.Buffer
	metrics.WritePrometheus(&buf)
	out := buf.String()
	if strings.Contains(out, `op="open"`) {
		t.Fatalf("warm open must not be recorded in lifecycle metrics:\n%s", out)
	}
	for _, want := range []string{
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="create",outcome="ok"} 1`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="create",outcome="error"} 1`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="sleep",outcome="ok"} 1`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="wake",outcome="ok"} 1`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="reclaim",outcome="error"} 1`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="reclaim",outcome="ok"} 1`,
		`mochy_sandbox_op_duration_seconds_count{provider="fake",op="preflight",outcome="error"} 0`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("missing metric %q in output:\n%s", want, out)
		}
	}

	// 7. Preflight isolation failure records op="preflight", outcome="error".
	sbBackend.SetDaemonStatus(execenv.DaemonStatus{
		ID:                "daemon-obs",
		IsolationVerified: false,
		IsolationError:    "firewall unavailable",
	})
	if _, err := lc.CreateUserWorld(t.Context(), alice, app.CreateWorldReq{
		Trust:      domain.TrustIsolated,
		Persistent: false,
	}); !errors.Is(err, app.ErrIsolationUnavailable) {
		t.Fatalf("expected ErrIsolationUnavailable, got %v", err)
	}
	var preBuf bytes.Buffer
	metrics.WritePrometheus(&preBuf)
	if !strings.Contains(preBuf.String(), `mochy_sandbox_op_duration_seconds_count{provider="fake",op="preflight",outcome="error"} 1`) {
		t.Fatalf("missing preflight error metric:\n%s", preBuf.String())
	}
}
