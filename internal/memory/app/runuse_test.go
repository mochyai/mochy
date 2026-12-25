package app

import (
	"context"
	"slices"
	"testing"
	"time"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/domain"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/toolrt/pathpolicytest"
)

// fakeEpochContributor is a test implementation of inject.EpochContributor.
type fakeEpochContributor func(context.Context, inject.EpochReq) ([]string, error)

func (f fakeEpochContributor) EpochEnabled(context.Context, store.Snapshot, inject.EpochScopeReq) (bool, error) {
	return true, nil
}

func (f fakeEpochContributor) ContributeEpoch(ctx context.Context, r inject.EpochReq) ([]string, error) {
	return f(ctx, r)
}

var _ inject.EpochContributor = fakeEpochContributor(nil)

// Outbound port test fakes for SettingsRepo, StateRepo, and V2Repo.
type fakeSettingsRepo struct{}

func (fakeSettingsRepo) Get(context.Context, kernel.OwnerID) (domain.MemorySettings, uint64, error) {
	return domain.NewSettings(""), 0, nil
}
func (fakeSettingsRepo) Save(context.Context, domain.MemorySettings, uint64) error { return nil }

type fakeStateRepo struct{}

func (fakeStateRepo) LockUser(kernel.OwnerID) error              { return nil }
func (fakeStateRepo) MaxThreadCount(kernel.OwnerID) (int, error) { return 0, nil }
func (fakeStateRepo) Clear(kernel.OwnerID) error                 { return nil }
func (fakeStateRepo) Thread(kernel.OwnerID, kernel.BranchID) (Thread, bool, error) {
	return Thread{}, false, nil
}
func (fakeStateRepo) ListLegacyOutputs(kernel.OwnerID) ([]domain.Stage1Output, error) {
	return nil, nil
}
func (fakeStateRepo) ListLegacyThreads(kernel.OwnerID) ([]Thread, error) { return nil, nil }
func (fakeStateRepo) DeleteBranchThreads(kernel.OwnerID, []kernel.BranchID) error {
	return nil
}

type fakeV2Repo struct{}

func (fakeV2Repo) LockScope(kernel.OwnerID, string) error              { return nil }
func (fakeV2Repo) GetResetEpoch(kernel.OwnerID, string) (int64, error) { return 0, nil }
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
func (fakeV2Repo) SettingsEnabled(context.Context, kernel.OwnerID) (bool, error)    { return true, nil }
func (fakeV2Repo) MoveGlobalRows(kernel.OwnerID, string, int64) error               { return nil }
func (fakeV2Repo) Migrated(kernel.OwnerID, string, string) (bool, error)            { return false, nil }
func (fakeV2Repo) MarkMigrated(kernel.OwnerID, string, string, time.Time) (bool, error) {
	return true, nil
}
func (fakeV2Repo) UnmarkMigrated(kernel.OwnerID, string, string) error { return nil }
func (fakeV2Repo) GetGardenState(kernel.OwnerID, string) (domain.GardenState, error) {
	return domain.GardenState{}, nil
}
func (fakeV2Repo) SaveGardenState(kernel.OwnerID, string, domain.GardenState) error { return nil }

var (
	_ SettingsRepo = fakeSettingsRepo{}
	_ StateRepo    = fakeStateRepo{}
	_ V2ReadRepo   = fakeV2Repo{}
	_ V2Repo       = fakeV2Repo{}
)

type fakeCloud struct{ local string }

func (c fakeCloud) LocalRoot() string { return c.local }
func (fakeCloud) PrepareWrite(context.Context, kernel.OwnerID, string, []byte, string) (CloudWrite, string, error) {
	return nil, "", nil
}
func (fakeCloud) WriteIf(context.Context, kernel.OwnerID, string, []byte, string, func(context.Context) error) error {
	return nil
}
func (fakeCloud) List(context.Context, kernel.OwnerID) (map[string]domain.ListedFile, error) {
	return nil, nil
}
func (fakeCloud) Read(context.Context, kernel.OwnerID, string) ([]byte, string, error) {
	return nil, "", nil
}
func (fakeCloud) Write(context.Context, kernel.OwnerID, string, []byte, string) error { return nil }
func (fakeCloud) Delete(context.Context, kernel.OwnerID, string, string) error        { return nil }
func (fakeCloud) DeleteIf(context.Context, kernel.OwnerID, string, string, func(context.Context) error) error {
	return nil
}
func (fakeCloud) DeleteIn(context.Context, store.Tx, kernel.OwnerID, string, string) error {
	return nil
}

func TestEpochContributorPreRecallAndPathPolicyGates(t *testing.T) {
	var c inject.EpochContributor = fakeEpochContributor(func(_ context.Context, r inject.EpochReq) ([]string, error) {
		return []string{"epoch:" + string(r.Branch)}, nil
	})
	got, err := c.ContributeEpoch(t.Context(), inject.EpochReq{Owner: "o1", Tree: "t1", Branch: "b1", Run: "r1", HasCloudSpace: true})
	if err != nil || !slices.Equal(got, []string{"epoch:b1"}) {
		t.Fatalf("fake contributor = %q %v", got, err)
	}

	cfg := domain.DefaultConfig()
	cfg.Enabled = true
	svc := New(cfg, Deps{Cloud: fakeCloud{}})

	// Maintenance preset self-skips ContributeEpoch without touching DB.
	frags, err := svc.ContributeEpoch(t.Context(), inject.EpochReq{
		Owner: "o1", Branch: "b-maint", SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID,
	})
	if err != nil || len(frags) != 0 {
		t.Fatalf("maintenance ContributeEpoch = (%v, %v), want empty", frags, err)
	}

	// Librarian run gets strict AllowOnly jail on cloud .agents/memories.
	pol, err := svc.ResolvePathPolicy(t.Context(), toolrt.PathPolicyReq{
		Owner: "o1", Branch: "b-maint", SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID, Hidden: true,
	})
	if err != nil || pol == nil {
		t.Fatalf("maintenance ResolvePathPolicy = (%v, %v)", pol, err)
	}
	if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathRead, "notes/secret.txt"); err == nil {
		t.Fatal("maintenance jail allowed reading outside memory root")
	}
	if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathRead, ".agents/memories/global/summary.md"); err != nil {
		t.Fatalf("maintenance jail rejected reading summary inside memory root: %v", err)
	}
	if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/global/summary.md"); err == nil {
		t.Fatal("maintenance jail allowed writing global/summary.md")
	}
	if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/sections/work/summary.md"); err == nil {
		t.Fatal("maintenance jail allowed writing sections/*/summary.md")
	}
	if err := pol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/global/cards/pref.md"); err != nil {
		t.Fatalf("maintenance jail rejected writing card inside memory root: %v", err)
	}

	if pol.OnRead != nil {
		t.Fatal("maintenance ResolvePathPolicy must not attach OnRead")
	}

	// Foreground run has no path jail, shares DenyWrite rules, and attaches
	// foreground Commit + OnRead hooks; hidden non-maintenance runs skip OnRead.
	fgPol, err := svc.ResolvePathPolicy(t.Context(), toolrt.PathPolicyReq{
		Owner: "o1", Branch: "b1", SourceKind: string(agentdomain.RefBuiltin), SourceID: "builtin:agent",
	})
	if err != nil || fgPol == nil || len(fgPol.AllowOnly) != 0 || fgPol.Commit == nil || fgPol.OnRead == nil || len(fgPol.DenyWrite) == 0 {
		t.Fatalf("foreground ResolvePathPolicy = (%+v, %v), want DenyWrite + Commit + OnRead", fgPol, err)
	}
	hiddenPol, err := svc.ResolvePathPolicy(t.Context(), toolrt.PathPolicyReq{
		Owner: "o1", Branch: "b-hid", Hidden: true, SourceKind: string(agentdomain.RefBuiltin), SourceID: "builtin:agent",
	})
	if err != nil || hiddenPol == nil || hiddenPol.OnRead != nil {
		t.Fatalf("hidden ResolvePathPolicy = (%+v, %v), want nil OnRead", hiddenPol, err)
	}
	if err := fgPol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, "notes/secret.txt"); err != nil {
		t.Fatalf("foreground policy denied non-memory write: %v", err)
	}
	for _, denied := range []string{
		".agents/memories/global/summary.md",
		".agents/memories/Global/Summary.md",
		".agents/memories/sections/work/summary.md",
		".agents/memories/sections/new/summary.md",
		".agents/memories/sections/global/summary.md",
	} {
		if err := fgPol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, denied); err == nil {
			t.Fatalf("foreground policy allowed writing %s", denied)
		}
	}
	if err := fgPol.Check(toolrt.PathSpaceCloud, toolrt.PathWrite, ".agents/memories/global/cards/pref.md"); err != nil {
		t.Fatalf("foreground policy denied card write: %v", err)
	}
}

func TestPathPolicyResolverContract(t *testing.T) {
	req := toolrt.PathPolicyReq{
		Owner: "o1", Tree: "t1", Branch: "b1", Run: "r1",
		SourceKind: string(agentdomain.RefBuiltin), SourceID: rundomain.MaintenancePresetID, Hidden: true,
	}
	t.Run("cloud", func(t *testing.T) {
		svc := New(domain.DefaultConfig(), Deps{Cloud: fakeCloud{}})
		pathpolicytest.Run(t, svc, req, toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: ".agents/memories"}, nil)
	})
	t.Run("local", func(t *testing.T) {
		dir := t.TempDir()
		world, err := execenv.NewRootWorld(dir)
		if err != nil {
			t.Fatal(err)
		}
		svc := New(domain.DefaultConfig(), Deps{Cloud: fakeCloud{local: dir}, LocalWorld: world})
		pathpolicytest.Run(t, svc, req, toolrt.PathRule{Space: toolrt.PathSpaceWorld, Prefix: dir}, world)
	})
}
