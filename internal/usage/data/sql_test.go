package data_test

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/usage/app"
	usagedata "github.com/mochyai/mochy/internal/usage/data"
	"github.com/mochyai/mochy/internal/usage/domain"
)

func TestMigrationParity(t *testing.T) {
	t.Parallel()
	matrix.CheckMigrationParity(t, []store.Migrations{usagedata.Migrations()})
}

func TestRepository(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{usagedata.Migrations()}, func(t *testing.T, db store.DB) {
		for _, c := range []struct {
			name string
			fn   func(*testing.T, store.DB)
		}{
			{"Credit", testCredit},
			{"Debit", testDebit},
			{"RecordRoundTrip", testRecordRoundTrip},
			{"InsertDuplicate", testInsertDuplicate},
			{"SaveCAS", testSaveCAS},
			{"OpenByAttempt", testOpenByAttempt},
			{"RollupsMergeAndCancel", testRollupsMerge},
			{"BeginFinishFlow", testBeginFinishFlow},
			{"FenceRejectsStaleBegin", testFenceRejectsStaleBegin},
			{"InterruptAndLateUpgrade", testInterruptAndLateUpgrade},
			{"RunScopes", testRunScopes},
			{"OwnerIsolation", testOwnerIsolation},
			{"SiteHourly", testSiteHourly},
			{"RequestsPaging", testRequestsPaging},
			{"RunRequests", testRunRequests},
			{"ViewsResetOnReadRetry", testViewsResetOnReadRetry},
			{"ConcurrentRollups", testConcurrentRollups},
			{"BalanceChargesThroughRecords", testBalanceChargesThroughRecords},
			{"BalanceConcurrency", testBalanceConcurrency},
			{"BalanceAdmission", testBalanceAdmission},
			{"BalanceLateFinishCharged", testBalanceLateFinishCharged},
			{"BalanceImplausibleReportRefused", testBalanceImplausibleReportRefused},
			{"BalanceSharedPool", testBalanceSharedPool},
			{"PositiveCreditedChannels", testPositiveCreditedChannels},
		} {
			t.Run(c.name, func(t *testing.T) { c.fn(t, db) })
		}
	})
}

var t0 = time.Date(2026, 10, 30, 9, 15, 0, 0, time.UTC)

// attr is a complete attribution of owner on a root run; tests vary it.
func attr(owner string, ref kernel.LeaseRef) domain.Attribution {
	return domain.Attribution{
		Owner: kernel.OwnerID(owner), TreeID: "tree-1", BranchID: "br-1",
		Lineage:   domain.Lineage{RunID: "run-1", RootRunID: "run-1"},
		AttemptID: domain.AttemptIDOf(ref), Purpose: "run",
		CatalogModelID: "gpt", ChannelID: "ch-1", UpstreamModel: "gpt-up", ThinkingLevel: "high",
	}
}

func begun(t *testing.T, id string, a domain.Attribution, at time.Time) *domain.UsageRecord {
	t.Helper()
	r, _, err := domain.Begin(domain.RequestID(id), a, at)
	if err != nil {
		t.Fatalf("begin %s: %v", id, err)
	}
	return r
}

// inTx runs fn on repositories bound to one Tx.
func inTx(t *testing.T, db store.DB, fn func(ctx context.Context, r app.Repos) error) error {
	t.Helper()
	return db.InTx(t.Context(), func(ctx context.Context, tx store.Tx) error {
		return fn(ctx, usagedata.Bind(tx))
	})
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}

func get(t *testing.T, db store.DB, id string) (*domain.UsageRecord, int64) {
	t.Helper()
	var rec *domain.UsageRecord
	var ver int64
	must(t, "get "+id, inTx(t, db, func(ctx context.Context, r app.Repos) error {
		var err error
		rec, ver, err = r.Records().Get(ctx, domain.RequestID(id))
		return err
	}))
	return rec, ver
}

func sameSnap(t *testing.T, what string, got, want domain.Snapshot) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%s:\n got %+v\nwant %+v", what, got, want)
	}
}
