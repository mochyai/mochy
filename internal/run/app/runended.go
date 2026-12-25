package app

import (
	"context"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/store"
)

// OnRunEnded is the "run ended" registration point (D-r1-5). A context
// above run implements it and host registers it; the run end calls each in
// registration order in the run end Tx. As D-int-40 it writes only its own
// tables or enqueues a work item through tx, opens no Tx and does no I/O;
// an error rolls the run end back.
type OnRunEnded func(ctx context.Context, tx store.Tx, e domain.RunEnded) error

// OnRunStarted is the "run started" registration point. Reactions run in
// admission's Tx after the input is written.
type OnRunStarted func(ctx context.Context, tx store.Tx, e domain.RunStarted) error

// OnBranchesPurged is the "branches purged" registration point. Contexts above
// run (such as memory) register callbacks that delete their orphaned per-branch
// rows inside PurgeDeleted's transaction. Callbacks must write only their own
// tables through tx, open no Tx, and perform no I/O.
type OnBranchesPurged func(ctx context.Context, tx store.Tx, byOwner map[kernel.OwnerID][]kernel.BranchID) error
