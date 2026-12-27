package data_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	pushdata "github.com/mochyai/mochy/internal/push/data"
	"github.com/mochyai/mochy/internal/push/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	storetest.CheckMigrationParity(t, []store.Migrations{pushdata.Migrations()})
}

func TestPushStoreMatrix(t *testing.T) {
	tokA := domain.DeviceToken(strings.Repeat("a1", 32))
	tokB := domain.DeviceToken(strings.Repeat("b2", 32))
	actA := domain.DeviceToken(strings.Repeat("c3", 32))
	actB := domain.DeviceToken(strings.Repeat("d4", 32))
	t0 := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	matrix.Run(t, []store.Migrations{pushdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		st := pushdata.New(db)
		owner := kernel.OwnerID("owner-1")
		branch := kernel.BranchID("branch-1")

		// Initially no targets.
		hasTarget := func() bool {
			t.Helper()
			var ok bool
			if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				var err error
				ok, err = st.HasTargetsIn(ctx, tx, owner, branch)
				return err
			}); err != nil {
				t.Fatal(err)
			}
			return ok
		}
		if hasTarget() {
			t.Fatal("HasTargetsIn = true on empty store")
		}

		// Upsert + update on conflict.
		if err := st.UpsertDevice(ctx, domain.DeviceRegistration{
			Owner: owner, DeviceID: "dev-1", Platform: domain.PlatformIOS,
			Environment: domain.EnvSandbox, DeviceToken: tokA, SessionID: "sess-1", UpdatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
		if !hasTarget() {
			t.Fatal("HasTargetsIn = false after device upsert")
		}
		if err := st.UpsertDevice(ctx, domain.DeviceRegistration{
			Owner: owner, DeviceID: "dev-1", Platform: domain.PlatformIOS,
			Environment: domain.EnvProduction, DeviceToken: tokB, SessionID: "sess-2", UpdatedAt: t0.Add(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		devs, err := st.ListByOwner(ctx, owner)
		if err != nil || len(devs) != 1 || devs[0].DeviceToken != tokB || devs[0].Environment != domain.EnvProduction || devs[0].SessionID != "sess-2" {
			t.Fatalf("ListByOwner = %+v, %v", devs, err)
		}

		// DeleteDeviceIfToken ignores stale token and deletes matching token.
		if err := st.DeleteDeviceIfToken(ctx, owner, "dev-1", tokA); err != nil {
			t.Fatal(err)
		}
		if devs, _ := st.ListByOwner(ctx, owner); len(devs) != 1 {
			t.Fatalf("stale token delete removed active token: %+v", devs)
		}

		// Branch live activities upsert, list, delete by token guard.
		if err := st.UpsertBranchActivity(ctx, domain.BranchActivityRegistration{
			Owner: owner, Branch: branch, DeviceID: "dev-1",
			Environment: domain.EnvProduction, ActivityToken: actA, SessionID: "sess-2", UpdatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertBranchActivity(ctx, domain.BranchActivityRegistration{
			Owner: owner, Branch: branch, DeviceID: "dev-1",
			Environment: domain.EnvProduction, ActivityToken: actB, SessionID: "sess-2", UpdatedAt: t0.Add(time.Minute),
		}); err != nil {
			t.Fatal(err)
		}
		acts, err := st.ListBranchActivities(ctx, owner, branch)
		if err != nil || len(acts) != 1 || acts[0].ActivityToken != actB {
			t.Fatalf("ListBranchActivities = %+v, %v", acts, err)
		}
		if err := st.DeleteBranchActivity(ctx, owner, branch, "dev-1", actA); err != nil {
			t.Fatal(err)
		}
		if acts, _ := st.ListBranchActivities(ctx, owner, branch); len(acts) != 1 {
			t.Fatalf("stale activity delete removed active token")
		}

		// DeleteBySession removes both device and activity for that session.
		if err := st.DeleteBySession(ctx, "sess-2"); err != nil {
			t.Fatal(err)
		}
		if devs, _ := st.ListByOwner(ctx, owner); len(devs) != 0 {
			t.Fatalf("devices survived DeleteBySession: %+v", devs)
		}
		if acts, _ := st.ListBranchActivities(ctx, owner, branch); len(acts) != 0 {
			t.Fatalf("activities survived DeleteBySession: %+v", acts)
		}

		// DeleteDevice removes both device and its branch activities.
		if err := st.UpsertDevice(ctx, domain.DeviceRegistration{
			Owner: owner, DeviceID: "dev-2", Platform: domain.PlatformIOS,
			Environment: domain.EnvSandbox, DeviceToken: tokA, SessionID: "sess-3", UpdatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.UpsertBranchActivity(ctx, domain.BranchActivityRegistration{
			Owner: owner, Branch: branch, DeviceID: "dev-2",
			Environment: domain.EnvSandbox, ActivityToken: actA, SessionID: "sess-3", UpdatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
		if err := st.DeleteDevice(ctx, owner, "dev-2"); err != nil {
			t.Fatal(err)
		}
		if hasTarget() {
			t.Fatal("targets remained after DeleteDevice")
		}

		// Activity-only registration matches only its own branch.
		if err := st.UpsertBranchActivity(ctx, domain.BranchActivityRegistration{
			Owner: owner, Branch: branch, DeviceID: "dev-3",
			Environment: domain.EnvProduction, ActivityToken: actA, SessionID: "sess-4", UpdatedAt: t0,
		}); err != nil {
			t.Fatal(err)
		}
		if !hasTarget() {
			t.Fatal("HasTargetsIn = false for branch with live activity")
		}
		var otherBranchTarget bool
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var err error
			otherBranchTarget, err = st.HasTargetsIn(ctx, tx, owner, "other-branch")
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if otherBranchTarget {
			t.Fatal("HasTargetsIn = true for unrelated branch with no devices")
		}
	})
}
