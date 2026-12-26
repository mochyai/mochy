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
func (fakeV2Repo) GetState(kernel.OwnerID, string) (domain.MemoryState, bool, error) {
	return domain.MemoryState{}, false, nil
}
func (fakeV2Repo) GetCursors(kernel.OwnerID, string, []kernel.BranchID) (map[kernel.BranchID]domain.Cursor, error) {
	return nil, nil
}
func (fakeV2Repo) GetCard(kernel.OwnerID, string, string) (domain.CardRecord, bool, error) {
	return domain.CardRecord{}, false, nil
}
func (fakeV2Repo) ListCards(kernel.OwnerID, string, string) ([]domain.CardRecord, error) {
	return nil, nil
}
func (fakeV2Repo) SearchCards(kernel.OwnerID, string, string, string, int) ([]domain.SearchHit, error) {
	return nil, nil
}
func (fakeV2Repo) CountCards(kernel.OwnerID, string) (int, error) { return 0, nil }
func (fakeV2Repo) ReadMirrorSnapshot(kernel.OwnerID, string) (domain.MirrorSnapshot, error) {
	return domain.MirrorSnapshot{}, nil
}
func (fakeV2Repo) EnsureEnabledAt(kernel.OwnerID, string, time.Time) (time.Time, error) {
	return time.Time{}, nil
}
func (fakeV2Repo) TryAcquireActiveRun(kernel.OwnerID, string, kernel.RunID, domain.ActiveTarget, int64) (bool, error) {
	return true, nil
}
func (fakeV2Repo) ReleaseActiveRun(kernel.OwnerID, string, kernel.RunID, time.Time) (bool, error) {
	return true, nil
}
func (fakeV2Repo) RecordRunSuccess(kernel.OwnerID, string, time.Time) error { return nil }
func (fakeV2Repo) RecordRunFailure(kernel.OwnerID, string, time.Time, time.Time) (int64, error) {
	return 1, nil
}
func (fakeV2Repo) ResetScope(kernel.OwnerID, string) (int64, error) { return 1, nil }
func (fakeV2Repo) MarkSeeded(kernel.OwnerID, string, bool) error    { return nil }
func (fakeV2Repo) BumpRevisions(kernel.OwnerID, string) (int64, int64, error) {
	return 1, 1, nil
}
func (fakeV2Repo) PutCard(rec domain.CardRecord, _ string) (domain.CardRecord, error) {
	return rec, nil
}
func (fakeV2Repo) SeedCardIfAbsent(domain.CardRecord) (bool, error) { return true, nil }
func (fakeV2Repo) DeleteCard(kernel.OwnerID, string, string, string) error {
	return nil
}
func (fakeV2Repo) TouchCardUsed(kernel.OwnerID, string, int64, string, time.Time) error {
	return nil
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
func (fakeV2Repo) Migrated(kernel.OwnerID, string, string) (bool, error)             { return false, nil }
func (fakeV2Repo) MarkMigrated(kernel.OwnerID, string, string, time.Time) (bool, error) {
	return true, nil
}
func (fakeV2Repo) UnmarkMigrated(kernel.OwnerID, string, string) error { return nil }
func (fakeV2Repo) GetGardenState(kernel.OwnerID, string) (domain.GardenState, error) {
	return domain.GardenState{}, nil
}
func (fakeV2Repo) SaveGardenState(kernel.OwnerID, string, domain.GardenState) error { return nil }
func (fakeV2Repo) ListLegacyStage1Outputs(kernel.OwnerID) ([]domain.Stage1Output, map[string]kernel.BranchID, error) {
	return nil, nil, nil
}
func (fakeV2Repo) ListLegacyCardStats(kernel.OwnerID, string) (map[string]domain.CardStats, error) {
	return nil, nil
}
func (fakeV2Repo) ListCardsPage(kernel.OwnerID, string, string, int) ([]domain.CardRecord, int, error) {
	return nil, 0, nil
}
func (fakeV2Repo) CountSectionCards(kernel.OwnerID, string, string) (int, error) { return 0, nil }
func (fakeV2Repo) PopLegacyGardenState(kernel.OwnerID, string) (domain.GardenState, bool, error) {
	return domain.GardenState{}, false, nil
}

var (
	_ SettingsRepo = fakeSettingsRepo{}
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
		Tools: []string{ToolMemoryWrite},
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
