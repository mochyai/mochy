// Package worker holds the inbox's job handlers: the purge and a
// question's timeout.
package worker

import (
	"context"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/kernel"
)

// Jobs runs the inbox's work items.
type Jobs struct {
	purge *app.Purge
}

func NewJobs(d app.Deps, c app.Clock) *Jobs {
	return &Jobs{purge: app.NewPurge(d, c)}
}

// Purge runs one periodic purge with the default retention.
func (j *Jobs) Purge(ctx context.Context) error {
	return j.purge.Do(ctx, app.DefaultRetention)
}

// OnBranchesDeleted is the tail handler of conversation's BranchDeleted and
// TreeDeleted facts: host decodes them into bs and binds the tail Tx into r.
// It writes only inbox tables and opens no Tx, so the cursor and the effect
// commit together; it is idempotent under redelivery.
func OnBranchesDeleted(ctx context.Context, r app.Repos, bs []kernel.BranchID) error {
	return app.ForgetBranches(ctx, r, bs)
}
