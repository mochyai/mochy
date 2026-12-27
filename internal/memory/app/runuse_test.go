package app

import (
	"context"
	"slices"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// fakeEpochContributor is a test implementation of loopapp.EpochContributor.
type fakeEpochContributor func(context.Context, loopapp.EpochReq) ([]string, error)

func (f fakeEpochContributor) EpochEnabled(context.Context, store.Snapshot, loopapp.EpochScopeReq) (loopapp.EpochScopeState, error) {
	return loopapp.EpochScopeState{Enabled: true}, nil
}

func (f fakeEpochContributor) ContributeEpoch(ctx context.Context, r loopapp.EpochReq) ([]string, error) {
	return f(ctx, r)
}

func (f fakeEpochContributor) AnchorEpochTx(context.Context, store.Tx, loopapp.EpochAnchorReq) (bool, error) {
	return true, nil
}

var _ loopapp.EpochContributor = fakeEpochContributor(nil)

// Outbound port test fakes for SettingsRepo, V2ReadRepo, and V2Repo.
type fakeSettingsRepo struct{}

func (fakeSettingsRepo) Get(context.Context, kernel.OwnerID) (domain.MemorySettings, uint64, error) {
	return domain.NewSettings(""), 0, nil
}
func (fakeSettingsRepo) Save(context.Context, domain.MemorySettings, uint64) error { return nil }

type fakeV2Repo struct{}

func (fakeV2Repo) SettingsEnabled(context.Context, kernel.OwnerID) (bool, error) { return true, nil }
func (fakeV2Repo) LockScope(kernel.OwnerID, string) error                        { return nil }
func (fakeV2Repo) GetResetEpoch(kernel.OwnerID, string) (int64, error)           { return 0, nil }
func (fakeV2Repo) GetResetSweep(kernel.OwnerID, string, string) (domain.ResetSweep, error) {
	return domain.ResetSweep{}, nil
}
func (fakeV2Repo) GetState(kernel.OwnerID, string) (domain.MemoryState, bool, error) {
	return domain.MemoryState{}, false, nil
}
func (fakeV2Repo) GetCursors(kernel.OwnerID, string, []kernel.BranchID) (map[kernel.BranchID]domain.Cursor, error) {
	return nil, nil
}
func (fakeV2Repo) LegacyDisabledBranches(kernel.OwnerID, []kernel.BranchID) (map[kernel.BranchID]bool, error) {
	return nil, nil
}
func (fakeV2Repo) EnsureEnabledAt(kernel.OwnerID, string, time.Time) (time.Time, error) {
	return time.Time{}, nil
}
func (fakeV2Repo) TryAcquireActiveRun(kernel.OwnerID, string, kernel.RunID, domain.ActiveTarget, map[string]domain.HandedEdit, int64) (bool, error) {
	return true, nil
}
func (fakeV2Repo) ReleaseActiveRun(kernel.OwnerID, string, kernel.RunID, time.Time) (bool, error) {
	return true, nil
}
func (fakeV2Repo) SaveSummaryState(kernel.OwnerID, string, int64, domain.SummaryStatePatch) error {
	return nil
}
func (fakeV2Repo) RecordRunSuccess(kernel.OwnerID, string, time.Time) error { return nil }
func (fakeV2Repo) RecordRunFailure(kernel.OwnerID, string, time.Time, time.Time) (int64, error) {
	return 1, nil
}
func (fakeV2Repo) ResetScope(kernel.OwnerID, string) (int64, error) { return 1, nil }
func (fakeV2Repo) GetScopeRoot(kernel.OwnerID, string) (string, bool, error) {
	return "", false, nil
}
func (fakeV2Repo) SetScopeRoot(kernel.OwnerID, string, string) error { return nil }
func (fakeV2Repo) ClearScopeRootState(kernel.OwnerID, string, time.Time) (kernel.RunID, kernel.RunID, error) {
	return "", "", nil
}
func (fakeV2Repo) GetCursor(kernel.OwnerID, string, kernel.BranchID) (domain.Cursor, bool, error) {
	return domain.Cursor{}, false, nil
}
func (fakeV2Repo) InitForkCursor(kernel.OwnerID, string, kernel.BranchID, kernel.BranchID, kernel.Seq) (domain.Cursor, error) {
	return domain.Cursor{}, nil
}
func (fakeV2Repo) ScheduleBranchDue(kernel.OwnerID, string, kernel.BranchID, time.Time) (*time.Time, error) {
	return nil, nil
}
func (fakeV2Repo) AdvanceCursor(kernel.OwnerID, string, kernel.BranchID, kernel.Seq, *time.Time, int64) (*time.Time, error) {
	return nil, nil
}
func (fakeV2Repo) MarkCursorClosed(kernel.OwnerID, string, kernel.BranchID) (*time.Time, error) {
	return nil, nil
}
func (fakeV2Repo) MinDueAt(kernel.OwnerID, string) (*time.Time, error) { return nil, nil }
func (fakeV2Repo) ListDueCursors(kernel.OwnerID, string, time.Time, bool, int) ([]domain.Cursor, error) {
	return nil, nil
}
func (fakeV2Repo) ListOpenCursors(kernel.OwnerID, string) ([]kernel.BranchID, error) { return nil, nil }
func (fakeV2Repo) DeleteBranchCursors(kernel.OwnerID, []kernel.BranchID) error       { return nil }
func (fakeV2Repo) TouchCardUsed(kernel.OwnerID, string, string, time.Time, time.Time) error {
	return nil
}
func (fakeV2Repo) DeleteCardStatsForPaths(kernel.OwnerID, string, []string, time.Time) error {
	return nil
}
func (fakeV2Repo) ListCardStats(kernel.OwnerID, string) ([]domain.CardStats, error) { return nil, nil }
func (fakeV2Repo) MoveGlobalRows(kernel.OwnerID, string, int64) error               { return nil }
func (fakeV2Repo) Migrated(kernel.OwnerID, string, string) (bool, error)            { return false, nil }
func (fakeV2Repo) MarkMigrated(kernel.OwnerID, string, string, time.Time) (bool, error) {
	return true, nil
}
func (fakeV2Repo) UnmarkMigrated(kernel.OwnerID, string, string) error { return nil }
func (fakeV2Repo) GetGardenState(kernel.OwnerID, string, int64) (domain.GardenState, error) {
	return domain.GardenState{}, nil
}
func (fakeV2Repo) SaveGardenState(kernel.OwnerID, string, int64, domain.GardenState, time.Time) error {
	return nil
}
func (fakeV2Repo) UpsertResetSweep(kernel.OwnerID, string, string, int64, bool) error { return nil }
func (fakeV2Repo) SetResetSweepActive(kernel.OwnerID, string, string, int64, bool) error {
	return nil
}
func (fakeV2Repo) PutResetVictims(kernel.OwnerID, string, string, int64, []domain.ResetVictim) error {
	return nil
}
func (fakeV2Repo) ListResetVictims(kernel.OwnerID, string, string, int64, int) ([]domain.ResetVictim, error) {
	return nil, nil
}
func (fakeV2Repo) DeleteResetVictim(kernel.OwnerID, string, string, int64, string) (int64, error) {
	return 0, nil
}
func (fakeV2Repo) ClearOldResetVictims(kernel.OwnerID, string, string, int64) error { return nil }
func (fakeV2Repo) GetSummaryPublishMeta(kernel.OwnerID, string, string) (domain.SummaryPublishMeta, bool, error) {
	return domain.SummaryPublishMeta{}, false, nil
}
func (fakeV2Repo) UpsertSummaryPublishMeta(domain.SummaryPublishMeta) error      { return nil }
func (fakeV2Repo) DeleteSummaryPublishMeta(kernel.OwnerID, string, string) error { return nil }
func (fakeV2Repo) ClearSummaryPublishMeta(kernel.OwnerID, string) error          { return nil }
func (fakeV2Repo) GetEpochAnchor(kernel.OwnerID, string, kernel.BranchID, kernel.Seq) (int64, bool, error) {
	return 0, false, nil
}
func (fakeV2Repo) PutEpochAnchor(kernel.OwnerID, string, kernel.BranchID, kernel.Seq, int64) error {
	return nil
}
func (fakeV2Repo) DeleteBranchEpochAnchors(kernel.OwnerID, []kernel.BranchID) error { return nil }

type fakeThreadsRepo struct{}

func (fakeThreadsRepo) Get(kernel.OwnerID, kernel.BranchID) (Thread, bool, error) {
	return Thread{}, false, nil
}
func (fakeThreadsRepo) List(kernel.OwnerID) ([]Thread, error)                  { return nil, nil }
func (fakeThreadsRepo) DeleteBranches(kernel.OwnerID, []kernel.BranchID) error { return nil }

type fakeStateRepo struct{}

func (fakeStateRepo) LockUser(kernel.OwnerID) error              { return nil }
func (fakeStateRepo) MaxThreadCount(kernel.OwnerID) (int, error) { return 0, nil }
func (fakeStateRepo) Clear(kernel.OwnerID) error                 { return nil }
func (fakeStateRepo) ListLegacyOutputs(kernel.OwnerID) ([]domain.Stage1Output, error) {
	return nil, nil
}

var (
	_ SettingsRepo = fakeSettingsRepo{}
	_ ThreadsRepo  = fakeThreadsRepo{}
	_ StateRepo    = fakeStateRepo{}
	_ V2ReadRepo   = fakeV2Repo{}
	_ V2Repo       = fakeV2Repo{}
)

func TestEpochContributorGates(t *testing.T) {
	var c loopapp.EpochContributor = fakeEpochContributor(func(_ context.Context, r loopapp.EpochReq) ([]string, error) {
		return []string{"epoch:" + string(r.Branch)}, nil
	})
	got, err := c.ContributeEpoch(t.Context(), loopapp.EpochReq{Owner: "o1", Tree: "t1", Branch: "b1", Run: "r1"})
	if err != nil || !slices.Equal(got, []string{"epoch:b1"}) {
		t.Fatalf("fake contributor = %q %v", got, err)
	}

	cfg := domain.DefaultConfig()
	cfg.Enabled = true
	svc := New(cfg, Deps{})

	// Maintenance preset self-skips ContributeEpoch and EpochEnabled without touching DB.
	st, err := svc.EpochEnabled(t.Context(), nil, loopapp.EpochScopeReq{
		Owner: "o1", SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID,
		Tools: []string{"Write"},
	})
	if err != nil || st.Enabled {
		t.Fatalf("maintenance EpochEnabled = (%+v, %v), want disabled", st, err)
	}
	frags, err := svc.ContributeEpoch(t.Context(), loopapp.EpochReq{
		Owner: "o1", Branch: "b-maint", SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID,
	})
	if err != nil || len(frags) != 0 {
		t.Fatalf("maintenance ContributeEpoch = (%v, %v), want empty", frags, err)
	}
}
