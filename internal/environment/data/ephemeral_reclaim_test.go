package data_test

import (
	"context"
	"errors"
	"testing"
	"time"

	environmentdata "github.com/mochyai/mochy/internal/environment/data"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func TestListReclaimCandidatesIncludesPersonalEphemeralWorlds(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		repo := environmentdata.NewWorldsRepo(db)

		stoppedAt := t0.Add(-2 * time.Hour)
		cutoff := t0.Add(-time.Hour)

		personalEphemeral := makePrimaryWorld("w-pers-eph", "alice", stoppedAt)
		personalEphemeral.WorldKey = "personal/alice/ephem1"
		personalEphemeral.ContainerName = "mochy-111111111111111111111111"
		personalEphemeral.Persistent = false
		personalEphemeral.IsDefault = false
		personalEphemeral.StoppedAt = stoppedAt

		personalPersistent := makePrimaryWorld("w-pers-keep", "alice", stoppedAt)
		personalPersistent.StoppedAt = stoppedAt

		isolatedEphemeral := makeIsolatedWorld("w-iso-eph", "alice", "bnd-1", stoppedAt)
		isolatedEphemeral.StoppedAt = stoppedAt

		for _, w := range []domain.World{personalEphemeral, personalPersistent, isolatedEphemeral} {
			if _, _, err := repo.CreateOrGet(ctx, w); err != nil {
				t.Fatalf("CreateOrGet(%s): %v", w.ID, err)
			}
		}

		got, err := repo.ListReclaimCandidates(ctx, cutoff, 10)
		if err != nil {
			t.Fatalf("ListReclaimCandidates: %v", err)
		}
		ids := map[string]bool{}
		for _, w := range got {
			ids[w.ID] = true
		}
		if !ids["w-pers-eph"] || !ids["w-iso-eph"] || ids["w-pers-keep"] {
			t.Fatalf("reclaim candidates = %v, want w-pers-eph and w-iso-eph only", ids)
		}
	})
}

func TestPurgeBranchesAndTreeIn(t *testing.T) {
	t.Parallel()
	matrix.Run(t, []store.Migrations{environmentdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		repos := environmentdata.New(db)
		bind := environmentdata.Binder(db)

		b1 := kernel.BranchID("br-purge-1")
		b2 := kernel.BranchID("br-purge-2")
		tree := kernel.TreeID("tr-purge")

		for _, br := range []kernel.BranchID{b1, b2} {
			e := domain.NewBranchEnv(br, "alice", tree)
			if _, err := repos.Branches.Save(ctx, e, 0); err != nil {
				t.Fatalf("save %s: %v", br, err)
			}
		}
		if err := repos.Trees.GrantCrossSession(ctx, tree); err != nil {
			t.Fatalf("grant cross session: %v", err)
		}

		// Purge inside a transaction and verify idempotent re-run.
		for range 2 {
			if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				r := bind(tx)
				if err := r.Branches.(interface {
					DeleteBranches(context.Context, []kernel.BranchID) error
				}).DeleteBranches(ctx, []kernel.BranchID{b1}); err != nil {
					return err
				}
				return r.Trees.(interface {
					DeleteTree(context.Context, kernel.TreeID) error
				}).DeleteTree(ctx, tree)
			}); err != nil {
				t.Fatalf("purge tx: %v", err)
			}
		}

		if _, _, err := repos.Branches.Get(ctx, b1); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("purged branch b1 = %v, want ErrNotFound", err)
		}
		if _, _, err := repos.Branches.Get(ctx, b2); err != nil {
			t.Fatalf("unpurged branch b2 = %v, want nil", err)
		}
		if granted, err := repos.Trees.CrossSession(ctx, tree); err != nil || granted {
			t.Fatalf("cross session after purge = (%v, %v), want (false, nil)", granted, err)
		}
	})
}
