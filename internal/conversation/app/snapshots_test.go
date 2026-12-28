package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type fakeViewer struct{ f *fake }

func (v fakeViewer) View(ctx context.Context, fn func(context.Context, Reads) error) error {
	return fn(ctx, v.f.read())
}

func (v fakeViewer) ReadBind(store.Snapshot) Reads { return v.f.read() }

func TestPutSnapshotsValidation(t *testing.T) {
	t.Parallel()
	f := newFake()
	ctx := t.Context()
	if err := f.Do(ctx, func(r Repos) error {
		return PutSnapshots(ctx, r, nil, t0)
	}); err != nil {
		t.Fatalf("empty PutSnapshots: %v", err)
	}
	if err := f.Do(ctx, func(r Repos) error {
		return PutSnapshots(ctx, r, []wire.ToolSnapshot{{Name: "Read"}}, t0)
	}); err == nil {
		t.Fatal("missing hash should fail")
	}
	if err := f.Do(ctx, func(r Repos) error {
		return PutSnapshots(ctx, r, []wire.ToolSnapshot{{Hash: "h1"}}, t0)
	}); err == nil {
		t.Fatal("missing name should fail")
	}
}

func TestReadMessagesCollectsAllEpochAndDeltaSnapshots(t *testing.T) {
	t.Parallel()
	f := newFake()
	ctx := t.Context()
	svc := NewService(f.deps(logicalclock.New(t0)).Bind, fakeViewer{f})

	sRead := wire.ToolSnapshot{Hash: "h-read", Name: "Read", Desc: "read", ParamsJSON: json.RawMessage(`{"type":"object"}`), CompatVersion: 1}
	sBash := wire.ToolSnapshot{Hash: "h-bash", Name: "Bash", Desc: "bash", CompatVersion: 1}
	sGrep := wire.ToolSnapshot{Hash: "h-grep", Name: "Grep", Desc: "grep", CompatVersion: 1}
	sWeb := wire.ToolSnapshot{Hash: "h-web", Name: "WebSearch", Desc: "web", CompatVersion: 1}

	var lease kernel.LeaseRef
	if err := f.Do(ctx, func(r Repos) (err error) {
		if err = NewOpenRoot().Do(ctx, r, "o1", "t1", "b1", t0); err != nil {
			return err
		}
		if err = PutSnapshots(ctx, r, []wire.ToolSnapshot{sRead, sBash, sGrep, sWeb}, t0); err != nil {
			return err
		}
		lease, err = r.Leases().Acquire(ctx, kernel.WriterKey("b1"))
		return err
	}); err != nil {
		t.Fatal(err)
	}

	entries := []wire.Entry{
		wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hi"}}},
		wire.Node{
			ID:   "e1",
			Role: wire.RoleInjection,
			ContextEpoch: &wire.ContextEpoch{
				Tools:            []wire.ToolRef{{Name: "Read", Hash: sRead.Hash}, {Name: "Bash", Hash: sBash.Hash}},
				InstructionsHash: "ih1",
				Reason:           wire.EpochReasonInitial,
			},
		},
		wire.Node{
			ID:   "d1",
			Role: wire.RoleInjection,
			ContextDelta: &wire.ContextDelta{
				AddTools: []wire.ToolRef{{Name: "Grep", Hash: sGrep.Hash}},
			},
		},
		wire.Node{ID: "a1", Role: wire.RoleAssistant, Parts: wire.Parts{wire.Text{Text: "ok"}}},
		wire.Segment{UpTo: wire.NodeRef{Branch: "b1", Seq: 2}, Summary: "sum"},
		// Epoch 2 dropped Bash and Grep; ReadMessages must STILL load their snapshots
		// from earlier Epoch/Delta nodes for fork_uncompacted recovery.
		wire.Node{
			ID:   "e2",
			Role: wire.RoleInjection,
			ContextEpoch: &wire.ContextEpoch{
				SegmentID:        "b1:6",
				Tools:            []wire.ToolRef{{Name: "Read", Hash: sRead.Hash}},
				InstructionsHash: "ih1",
				Reason:           wire.EpochReasonCompaction,
			},
		},
		wire.Node{
			ID:   "d2",
			Role: wire.RoleInjection,
			ContextDelta: &wire.ContextDelta{
				AddTools: []wire.ToolRef{{Name: "WebSearch", Hash: sWeb.Hash}},
			},
		},
	}
	if err := f.Do(ctx, func(r Repos) error {
		_, _, err := NewAppendEntries().Do(ctx, r, "b1", 1, &lease, entries)
		return err
	}); err != nil {
		t.Fatal(err)
	}

	h, err := svc.ReadMessages(ctx, "b1")
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	want := map[string]wire.ToolSnapshot{
		sRead.Hash: sRead,
		sBash.Hash: sBash,
		sGrep.Hash: sGrep,
		sWeb.Hash:  sWeb,
	}
	if !reflect.DeepEqual(h.Snapshots, want) {
		t.Fatalf("Snapshots = %#v, want %#v", h.Snapshots, want)
	}
}

func TestImportWritesToolSnapshotsAtomically(t *testing.T) {
	t.Parallel()
	f := newFake()
	ctx := t.Context()
	clk := logicalclock.New(time.Date(2026, 11, 22, 0, 0, 0, 0, time.UTC))
	imp := NewImport(f.deps(clk), newHolds(), 10)
	svc := NewService(f.deps(clk).Bind, fakeViewer{f})

	snap := wire.ToolSnapshot{Hash: "h-imp", Name: "Read", Desc: "read", CompatVersion: 1}
	raw := func(e wire.Entry) wire.RawEntry {
		t.Helper()
		r, err := wire.Encode(e)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	res, err := imp.Do(ctx, kernel.Principal{Owner: "o1"}, "sync", 1, func(context.Context, int) (ImportItem, error) {
		return ImportItem{
			Key: "k-sync-1",
			ImportContent: domain.ImportContent{
				Title: "Synced",
				Raw: []wire.RawEntry{
					raw(wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "hello"}}}),
					raw(wire.Node{
						ID:   "e1",
						Role: wire.RoleInjection,
						ContextEpoch: &wire.ContextEpoch{
							Tools:            []wire.ToolRef{{Name: "Read", Hash: snap.Hash}},
							InstructionsHash: "ih1",
							Reason:           wire.EpochReasonInitial,
						},
					}),
				},
				ToolSnapshots: []wire.ToolSnapshot{snap},
			},
		}, nil
	})
	if err != nil {
		t.Fatalf("Import.Do: %v", err)
	}
	if len(res) != 1 || res[0].Err != nil {
		t.Fatalf("Import result = %+v", res)
	}
	h, err := svc.ReadMessages(ctx, res[0].Branch)
	if err != nil {
		t.Fatalf("ReadMessages: %v", err)
	}
	if got, ok := h.Snapshots[snap.Hash]; !ok || !reflect.DeepEqual(got, snap) {
		t.Fatalf("imported snapshot = %+v (ok=%v), want %+v", got, ok, snap)
	}

	// Importing a branch referencing a snapshot already present in CAS succeeds
	// without re-bundling ToolSnapshots.
	res2, err := imp.Do(ctx, kernel.Principal{Owner: "o1"}, "sync", 1, func(context.Context, int) (ImportItem, error) {
		return ImportItem{
			Key: "k-sync-existing-cas",
			ImportContent: domain.ImportContent{
				Title: "Reuses CAS",
				Raw: []wire.RawEntry{
					raw(wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "again"}}}),
					raw(wire.Node{
						ID:   "e1",
						Role: wire.RoleInjection,
						ContextEpoch: &wire.ContextEpoch{
							Tools:            []wire.ToolRef{{Name: "Read", Hash: snap.Hash}},
							InstructionsHash: "ih1",
							Reason:           wire.EpochReasonInitial,
						},
					}),
				},
			},
		}, nil
	})
	if err != nil || len(res2) != 1 || res2[0].Err != nil {
		t.Fatalf("import reusing CAS = (%+v, %v), want success", res2, err)
	}

	// Importing a branch referencing an unknown CAS hash or empty hash/name
	// must fail with ErrImportMalformed so no broken branch is committed.
	for _, tc := range []struct {
		name string
		key  string
		ref  wire.ToolRef
	}{
		{"missing CAS hash", "k-missing-cas", wire.ToolRef{Name: "Read", Hash: "h-does-not-exist"}},
		{"empty ref hash", "k-empty-hash", wire.ToolRef{Name: "Read", Hash: ""}},
		{"empty ref name", "k-empty-name", wire.ToolRef{Name: "", Hash: snap.Hash}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			resBad, err := imp.Do(ctx, kernel.Principal{Owner: "o1"}, "sync", 1, func(context.Context, int) (ImportItem, error) {
				return ImportItem{
					Key: tc.key,
					ImportContent: domain.ImportContent{
						Title: tc.name,
						Raw: []wire.RawEntry{
							raw(wire.Node{ID: "u1", Role: wire.RoleUser, Parts: wire.Parts{wire.Text{Text: "broken"}}}),
							raw(wire.Node{
								ID:   "e1",
								Role: wire.RoleInjection,
								ContextEpoch: &wire.ContextEpoch{
									Tools:            []wire.ToolRef{tc.ref},
									InstructionsHash: "ih1",
									Reason:           wire.EpochReasonInitial,
								},
							}),
						},
					},
				}, nil
			})
			if err != nil || len(resBad) != 1 || !errors.Is(resBad[0].Err, domain.ErrImportMalformed) {
				t.Fatalf("%s import = (%+v, %v), want ErrImportMalformed", tc.name, resBad, err)
			}
		})
	}
}
