package app_test

import (
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// TestEphemeralSleepAndAutoReclaimDrivenByPersistent verifies that
// CanAutoReclaim and IdleSleepAfter depend strictly on !w.Persistent rather
// than requiring w.Trust == TrustIsolated.
func TestEphemeralSleepAndAutoReclaimDrivenByPersistent(t *testing.T) {
	t.Parallel()
	lc := app.NewLifecycle(app.LifecycleConfig{
		IdleSleepAfter:         30 * time.Minute,
		IsolatedIdleSleepAfter: 15 * time.Minute,
	})

	personalEphemeral := domain.World{
		ID:         "w_ephem_personal",
		Owner:      kernel.OwnerID("u1"),
		Trust:      domain.TrustPersonal,
		Persistent: false,
	}
	if !personalEphemeral.CanAutoReclaim() {
		t.Fatalf("TrustPersonal + Persistent=false CanAutoReclaim = false, want true")
	}
	if got := lc.IdleSleepAfter(personalEphemeral); got != 15*time.Minute {
		t.Fatalf("TrustPersonal + Persistent=false IdleSleepAfter = %v, want 15m", got)
	}

	personalPersistent := domain.World{
		ID:         "w_pers_personal",
		Owner:      kernel.OwnerID("u1"),
		Trust:      domain.TrustPersonal,
		Persistent: true,
	}
	if personalPersistent.CanAutoReclaim() {
		t.Fatalf("TrustPersonal + Persistent=true CanAutoReclaim = true, want false")
	}
	if got := lc.IdleSleepAfter(personalPersistent); got != 30*time.Minute {
		t.Fatalf("TrustPersonal + Persistent=true IdleSleepAfter = %v, want 30m", got)
	}

	isolatedEphemeral := domain.World{
		ID:         "w_ephem_isolated",
		Owner:      kernel.OwnerID("u1"),
		Trust:      domain.TrustIsolated,
		BoundaryID: "b1",
		Persistent: false,
	}
	if !isolatedEphemeral.CanAutoReclaim() {
		t.Fatalf("TrustIsolated + Persistent=false CanAutoReclaim = false, want true")
	}
	if got := lc.IdleSleepAfter(isolatedEphemeral); got != 15*time.Minute {
		t.Fatalf("TrustIsolated + Persistent=false IdleSleepAfter = %v, want 15m", got)
	}

	// Reclaimed ephemeral worlds are never auto-reclaimed again.
	reclaimed := personalEphemeral
	reclaimed.ReclaimedAt = time.Unix(1000, 0).UTC()
	if reclaimed.CanAutoReclaim() {
		t.Fatalf("reclaimed world CanAutoReclaim = true, want false")
	}

	// Zero-value LifecycleConfig defaults both persistent and ephemeral sleep to 10m.
	defLC := app.NewLifecycle(app.LifecycleConfig{})
	if got := defLC.IdleSleepAfter(personalPersistent); got != 10*time.Minute {
		t.Fatalf("default persistent IdleSleepAfter = %v, want 10m", got)
	}
	if got := defLC.IdleSleepAfter(personalEphemeral); got != 10*time.Minute {
		t.Fatalf("default ephemeral IdleSleepAfter = %v, want 10m", got)
	}
	if got := defLC.IdleSleepAfter(isolatedEphemeral); got != 10*time.Minute {
		t.Fatalf("default isolated IdleSleepAfter = %v, want 10m", got)
	}
}
