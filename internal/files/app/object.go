package app

import (
	"context"
	"fmt"

	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// CheckAttachments verifies the attachments a user message references.
// Every entry point that accepts a message calls it. Only committed
// attachments qualify: entry objects are reclaimed once replaced, history
// is permanent.
type CheckAttachments struct{ tx txRepos }

func NewCheckAttachments(t store.Transactor, bind Binder) *CheckAttachments {
	return &CheckAttachments{tx: txRepos{t, bind}}
}

// Do returns the metadata in the order of ids.
func (u *CheckAttachments) Do(ctx context.Context, owner kernel.OwnerID, ids []domain.ObjectID) ([]ObjectMeta, error) {
	var objs []domain.Object
	err := u.tx.read(ctx, func(s Store) (err error) {
		objs = nil
		objs, err = s.Objects(owner, ids)
		return err
	})
	if err != nil {
		return nil, err
	}
	byID := make(map[domain.ObjectID]domain.Object, len(objs))
	for _, o := range objs {
		byID[o.ID()] = o
	}
	out := make([]ObjectMeta, len(ids))
	for i, id := range ids {
		o, ok := byID[id]
		switch {
		case !ok || o.Owner() != owner:
			return nil, fmt.Errorf("%w: object %s", domain.ErrNotFound, id)
		case o.Use() != domain.UseAttachment:
			return nil, fmt.Errorf("%w: object %s is not an attachment", domain.ErrObjectMisbound, id)
		case o.State() != domain.Committed:
			return nil, fmt.Errorf("%w: object %s is %s", domain.ErrObjectNotReady, id, o.State())
		}
		out[i] = metaOf(o)
	}
	return out, nil
}
