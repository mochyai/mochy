package app

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// KindReclaim is the work kind of reclaim items.
const KindReclaim = "files.reclaim"

// ReclaimPayload is the payload of a KindReclaim item; its key is
// "<objectID>@<stage>".
type ReclaimPayload struct {
	Owner    kernel.OwnerID  `json:"owner"`
	ObjectID domain.ObjectID `json:"object_id"`
	Stage    Stage           `json:"stage"`
}

// Work is the work.Queue command a reclaim is queued with, in the caller's
// tx. A repeated (kind, key) keeps the queued item.
type Work interface {
	EnqueueTx(ctx context.Context, tx store.Tx, req workapp.EnqueueReq) (workdomain.ItemID, bool, error)
}

// Binder binds a use case's tx or read snapshot: Rows is files' rows in it,
// files/data's Bind; Work queues the Changes' Reclaim items in a write tx.
type Binder struct {
	Rows func(s store.Snapshot) Store
	Work Work
}

// Bind returns the Store of tx whose Apply writes the rows, then queues
// the reclaims.
func (b Binder) Bind(ctx context.Context, tx store.Tx) Store {
	return queued{Store: b.Rows(tx), ctx: ctx, tx: tx, work: b.Work}
}

type queued struct {
	Store
	ctx  context.Context
	tx   store.Tx
	work Work
}

func (q queued) Apply(ch Changes) error {
	if err := q.Store.Apply(ch); err != nil {
		return err
	}
	for _, r := range ch.Reclaim {
		p, err := json.Marshal(ReclaimPayload{Owner: r.Owner, ObjectID: r.ID, Stage: r.Stage})
		if err != nil {
			return err
		}
		_, _, err = q.work.EnqueueTx(q.ctx, q.tx, workapp.EnqueueReq{Kind: KindReclaim,
			Key: workdomain.DedupeKey(string(r.ID) + "@" + string(r.Stage)), Payload: p, Due: r.At})
		if err != nil {
			return fmt.Errorf("files: enqueue reclaim of %s: %w", r.ID, err)
		}
	}
	return nil
}
