package sql_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"sync"
	"testing"
	"time"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/contracttest"
	agentsql "github.com/mochyai/mochy/internal/agent/data/sql"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestMigrationParity(t *testing.T) {
	matrix.CheckMigrationParity(t, []store.Migrations{agentsql.Migrations()})
}

func TestContract(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		s := agentsql.New(db, wallclock.Clock{})
		contracttest.Run(t, contracttest.Ports{
			Tx: db, Presets: s, Promotions: s, Bind: s.Bind, Hints: db.Hints(), HintTopic: actdomain.PrefTopic,
		})
	})
}

func TestListAtSharedSnapshotAndTx(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s := agentsql.New(db, wallclock.Clock{})
		owner := kernel.OwnerID("owner-listat")
		other := kernel.OwnerID("owner-other")
		mk := func(o kernel.OwnerID, id domain.PresetID, name, desc string) domain.Preset {
			p, _, err := domain.NewPreset(o, id, domain.Spec{Name: name, Description: desc, Mode: domain.ModeAgent})
			if err != nil {
				t.Fatal(err)
			}
			stored, err := s.Create(ctx, p)
			if err != nil {
				t.Fatal(err)
			}
			return stored
		}
		mk(owner, "p1", "First", "desc 1")
		mk(owner, "p2", "Second", "desc 2")
		mk(other, "p3", "Other", "desc 3")
		if err := s.Reorder(ctx, owner, []domain.PresetID{"p2", "p1"}); err != nil {
			t.Fatal(err)
		}

		want, err := s.List(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		if len(want) != 2 || want[0].ID() != "p2" || want[1].ID() != "p1" {
			t.Fatalf("List = %+v, want [p2 p1]", want)
		}

		// ListAt inside db.Read matches List exactly without opening another Tx.
		var fromRead []domain.Preset
		if err := db.Read(ctx, func(_ context.Context, sn store.Snapshot) error {
			var err error
			fromRead, err = s.ListAt(sn, owner)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(fromRead, want) {
			t.Fatalf("ListAt(Read) = %+v, want %+v", fromRead, want)
		}

		// ListAt inside db.InTx works because store.Tx embeds store.Snapshot.
		var fromTx []domain.Preset
		if err := db.InTx(ctx, func(_ context.Context, tx store.Tx) error {
			var err error
			fromTx, err = s.ListAt(tx, owner)
			return err
		}); err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(fromTx, want) {
			t.Fatalf("ListAt(InTx) = %+v, want %+v", fromTx, want)
		}
	})
}

func TestPresetImageModelPersists(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s := agentsql.New(db, wallclock.Clock{})
		p, _, err := domain.NewPreset("o1", "p-img", domain.Spec{
			Name: "Artist", Mode: domain.ModeAgent, Model: "m1", ImageModel: "img-1", ToolGroups: []string{"image"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Create(ctx, p); err != nil {
			t.Fatal(err)
		}
		got, err := s.Get(ctx, "o1", "p-img")
		if err != nil {
			t.Fatal(err)
		}
		if got.Spec().ImageModel != "img-1" {
			t.Fatalf("stored ImageModel = %q, want img-1", got.Spec().ImageModel)
		}
	})
}

type staticGroups []string

func (g staticGroups) KnownGroups(want []string) error {
	for _, w := range want {
		if !slices.Contains(g, w) {
			return errors.New("unknown group")
		}
	}
	return nil
}

func waitPresetsHint(t *testing.T, ch <-chan store.Hint, wantOwner kernel.OwnerID) {
	t.Helper()
	timer := time.NewTimer(5 * time.Second)
	defer timer.Stop()
	for {
		select {
		case h, ok := <-ch:
			if !ok {
				t.Fatal("hint channel closed before agent.presets hint arrived")
			}
			if h.Topic != actdomain.PrefTopic {
				continue
			}
			ph, err := actdomain.DecodePrefHint(h.Payload)
			if err != nil {
				t.Fatalf("decode PrefHint: %v", err)
			}
			if ph.Owner == wantOwner && ph.Topic == "agent.presets" {
				return
			}
		case <-timer.C:
			t.Fatalf("no agent.presets hint for owner %q published after PatchPresetOverrides", wantOwner)
		}
	}
}

func TestPatchPresetOverridesMatrix(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s := agentsql.New(db, wallclock.Clock{})
		owner := kernel.OwnerID("owner-patch")
		p := kernel.Principal{Owner: owner}

		base, _, err := domain.NewPreset(owner, "p1", domain.Spec{
			Name:         "Assistant",
			Description:  "Original description",
			Instructions: "Keep system prompt intact.",
			Model:        "m1",
			ImageModel:   "img-1",
			Thinking:     kernel.ThinkingHigh,
			Mode:         domain.ModeAgent,
			ToolGroups:   []string{"fs", "web"},
		})
		if err != nil {
			t.Fatal(err)
		}
		created, err := s.Create(ctx, base)
		if err != nil {
			t.Fatal(err)
		}
		other, _, err := domain.NewPreset(owner, "p2", domain.Spec{Name: "Taken", Mode: domain.ModeAgent})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Create(ctx, other); err != nil {
			t.Fatal(err)
		}

		hints := storetest.Subscribe(t, ctx, db, actdomain.PrefTopic)

		uc := app.NewPatchPresetOverrides(s, staticGroups{"fs", "web"}, nil, nil)
		newModel := domain.CatalogModelID("m2")
		clearImg := domain.CatalogModelID("")
		emptyTools := []string{}
		got, err := uc.Do(ctx, p, "p1", 1, nil, domain.PresetOverrides{
			Model:      &newModel,
			ImageModel: &clearImg,
			ToolGroups: &emptyTools,
		})
		if err != nil {
			t.Fatalf("PatchPresetOverrides = %v", err)
		}
		if got.Ref.Version != 2 || got.Spec.Instructions != "Keep system prompt intact." ||
			got.Spec.Description != "Original description" || got.Spec.Mode != domain.ModeAgent ||
			got.Spec.Model != "m2" || got.Spec.ImageModel != "" || len(got.Spec.ToolGroups) != 0 {
			t.Fatalf("patched = %+v", got)
		}

		// Re-read from storage and confirm protected fields, position, and created_at survived intact.
		stored, err := s.Get(ctx, owner, "p1")
		if err != nil {
			t.Fatalf("Get after patch = %v", err)
		}
		if stored.Version() != 2 || stored.Position() != created.Position() ||
			!stored.View().CreatedAt.Equal(created.View().CreatedAt) ||
			stored.Spec().Name != "Assistant" ||
			stored.Spec().Description != "Original description" ||
			stored.Spec().Instructions != "Keep system prompt intact." ||
			stored.Spec().Mode != domain.ModeAgent ||
			stored.Spec().Model != "m2" ||
			stored.Spec().ImageModel != "" ||
			stored.Spec().Thinking != kernel.ThinkingHigh ||
			len(stored.Spec().ToolGroups) != 0 {
			t.Fatalf("stored after patch = %+v (spec=%+v)", stored, stored.Spec())
		}

		waitPresetsHint(t, hints, owner)

		// Failed patches must leave version and stored fields untouched.
		if _, err := uc.Do(ctx, p, "p1", 1, nil, domain.PresetOverrides{Model: &newModel}); !errors.Is(err, domain.ErrConflict) {
			t.Fatalf("stale patch = %v, want ErrConflict", err)
		}
		taken := "Taken"
		if _, err := uc.Do(ctx, p, "p1", 2, &taken, domain.PresetOverrides{}); !errors.Is(err, domain.ErrNameTaken) {
			t.Fatalf("duplicate name patch = %v, want ErrNameTaken", err)
		}
		badThinking := kernel.ThinkingLevel("Bad Level")
		if _, err := uc.Do(ctx, p, "p1", 2, nil, domain.PresetOverrides{Thinking: &badThinking}); !errors.Is(err, domain.ErrInvalidSpec) {
			t.Fatalf("invalid thinking patch = %v, want ErrInvalidSpec", err)
		}
		afterFail, err := s.Get(ctx, owner, "p1")
		if err != nil {
			t.Fatalf("Get after failed patches = %v", err)
		}
		if afterFail.Version() != 2 || !reflect.DeepEqual(afterFail.Spec(), stored.Spec()) {
			t.Fatalf("failed patches mutated stored row: got v%d %+v, want v2 %+v", afterFail.Version(), afterFail.Spec(), stored.Spec())
		}
	})
}

// TestPatchPresetDeleteRecreateNoStaleOverwrite verifies that atomic Patch
// reads and updates the deleted row inside one write transaction, so
// interleaving Delete + Create of the same ID at version 1 never writes back
// stale instructions/description/mode from an earlier snapshot.
func TestPatchPresetDeleteRecreateNoStaleOverwrite(t *testing.T) {
	matrix.Run(t, []store.Migrations{agentsql.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		s := agentsql.New(db, wallclock.Clock{})
		owner := kernel.OwnerID("owner-aba")
		p := kernel.Principal{Owner: owner}
		uc := app.NewPatchPresetOverrides(s, staticGroups{"fs", "web"}, nil, nil)

		// 1. Sequential ABA: delete v1 and recreate same ID v1 with new protected
		// fields; Patch at expectedVersion=1 operates on the current v1 row and
		// preserves its new instructions, description and mode.
		v1Old, _, err := domain.NewPreset(owner, "p-seq", domain.Spec{
			Name:         "Alpha",
			Description:  "Old description",
			Instructions: "Old instructions",
			Model:        "m1",
			Mode:         domain.ModeAgent,
			ToolGroups:   []string{"fs"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Create(ctx, v1Old); err != nil {
			t.Fatal(err)
		}
		if err := s.Delete(ctx, owner, "p-seq", 1); err != nil {
			t.Fatal(err)
		}
		v1New, _, err := domain.NewPreset(owner, "p-seq", domain.Spec{
			Name:         "Alpha Reborn",
			Description:  "New description",
			Instructions: "New instructions",
			Model:        "m1",
			Mode:         domain.ModeAgent,
			ToolGroups:   []string{"web"},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := s.Create(ctx, v1New); err != nil {
			t.Fatal(err)
		}
		newModel := domain.CatalogModelID("m2")
		if _, err := uc.Do(ctx, p, "p-seq", 1, nil, domain.PresetOverrides{Model: &newModel}); err != nil {
			t.Fatalf("Patch after delete+recreate = %v", err)
		}
		got, err := s.Get(ctx, owner, "p-seq")
		if err != nil {
			t.Fatal(err)
		}
		if got.Version() != 2 || got.Spec().Name != "Alpha Reborn" ||
			got.Spec().Description != "New description" ||
			got.Spec().Instructions != "New instructions" ||
			got.Spec().Model != "m2" ||
			!slices.Equal(got.Spec().ToolGroups, []string{"web"}) {
			t.Fatalf("sequential ABA read-back = v%d %+v", got.Version(), got.Spec())
		}

		// 2. Concurrent interleaving of Patch(v1) vs Delete(v1)+Create(v1) over
		// repeated iterations: regardless of commit order, old instructions never
		// overwrite new instructions and stored state stays consistent.
		for i := range 12 {
			id := domain.PresetID("p-race-" + string(rune('a'+i)))
			orig, _, err := domain.NewPreset(owner, id, domain.Spec{
				Name:         "RaceOrig-" + string(id),
				Description:  "old-desc",
				Instructions: "old-instructions",
				Model:        "m1",
				Mode:         domain.ModeAgent,
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Create(ctx, orig); err != nil {
				t.Fatal(err)
			}
			reborn, _, err := domain.NewPreset(owner, id, domain.Spec{
				Name:         "RaceNew-" + string(id),
				Description:  "new-desc",
				Instructions: "new-instructions",
				Model:        "m1",
				Mode:         domain.ModeAgent,
			})
			if err != nil {
				t.Fatal(err)
			}

			start := make(chan struct{})
			var wg sync.WaitGroup
			var patchErr, delErr, createErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				m := domain.CatalogModelID("m2")
				_, patchErr = uc.Do(ctx, p, id, 1, nil, domain.PresetOverrides{Model: &m})
			}()
			go func() {
				defer wg.Done()
				<-start
				delErr = s.Delete(ctx, owner, id, 1)
				if delErr == nil {
					_, createErr = s.Create(ctx, reborn)
				}
			}()
			close(start)
			wg.Wait()

			if createErr != nil {
				t.Fatalf("iter %d: Create after Delete = %v", i, createErr)
			}
			final, err := s.Get(ctx, owner, id)
			if err != nil {
				t.Fatalf("iter %d: Get final = %v", i, err)
			}
			switch {
			case errors.Is(delErr, domain.ErrConflict):
				// Patch committed first; Delete saw v2 and returned ErrConflict.
				if patchErr != nil {
					t.Fatalf("iter %d: delErr=ErrConflict but patchErr=%v", i, patchErr)
				}
				if final.Version() != 2 || final.Spec().Instructions != "old-instructions" || final.Spec().Model != "m2" {
					t.Fatalf("iter %d (patch-first): final = v%d %+v", i, final.Version(), final.Spec())
				}
			case delErr == nil && (errors.Is(patchErr, domain.ErrPresetNotFound) || errors.Is(patchErr, domain.ErrConflict)):
				// Patch's DELETE observed the concurrent Delete and returned 0 rows.
				// The follow-up getPreset either saw the gap (ErrPresetNotFound) or,
				// under PG READ COMMITTED, saw the newly recreated row (ErrConflict).
				// Either way the reborn row must remain untouched at v1.
				if final.Version() != 1 || final.Spec().Instructions != "new-instructions" ||
					final.Spec().Description != "new-desc" || final.Spec().Model != "m1" {
					t.Fatalf("iter %d (patch-rejected): patchErr=%v final = v%d %+v", i, patchErr, final.Version(), final.Spec())
				}
			case delErr == nil && patchErr == nil:
				// Patch landed after Delete+Create committed: must preserve new protected fields!
				if final.Version() != 2 || final.Spec().Instructions != "new-instructions" ||
					final.Spec().Description != "new-desc" || final.Spec().Model != "m2" {
					t.Fatalf("iter %d (patch-after-recreate): stale overwrite or mismatch: v%d %+v", i, final.Version(), final.Spec())
				}
			default:
				t.Fatalf("iter %d: unexpected outcome patchErr=%v delErr=%v final=v%d %+v", i, patchErr, delErr, final.Version(), final.Spec())
			}
		}
	})
}
