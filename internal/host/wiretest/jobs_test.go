package wiretest

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/host/wire"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	monitordomain "github.com/mochyai/mochy/internal/monitor/domain"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/store"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var errBoom = errors.New("boom")

// jobsFake records every use case a kind calls and answers with result
// and err.
type jobsFake struct {
	calls  []string
	result runapp.AttemptResult
	err    error
	// again is when files.reclaim asks to run again.
	again time.Time
}

func (f *jobsFake) rec(s string, args ...any) error {
	f.calls = append(f.calls, fmt.Sprintf(s, args...))
	return f.err
}

func (f *jobsFake) RunAttempt(_ context.Context, a runapp.Attempt) (runapp.AttemptResult, error) {
	return f.result, f.rec("attempt %s %s canceled=%v gen=%d", a.Run, a.Exec, a.Canceled, a.Lease.Gen)
}
func (f *jobsFake) FailAbandonedRunIn(_ context.Context, _ runapp.EndScope, g runapp.GiveUp) error {
	return f.rec("giveup %s", g.Run)
}
func (f *jobsFake) WakeOnFacts(_ context.Context, j runapp.WakeJob, item string) error {
	return f.rec("wake %s %s", j.Branch, item)
}
func (f *jobsFake) Run(_ context.Context, p toolsapp.AwaitPayload, l kernel.LeaseRef, _ <-chan struct{}) error {
	return f.rec("await %s gen=%d", p.Deferred.Exec, l.Gen)
}
func (f *jobsFake) GivenUpIn(_ context.Context, _ store.Tx, item workdomain.ItemID) error {
	return f.rec("given up %s", item)
}
func (f *jobsFake) TimeOut(_ context.Context, id inboxdomain.QuestionID) error {
	return f.rec("timeout %s", id)
}

func (f *jobsFake) Sweep(context.Context) error { return f.rec("sweep") }

func (f *jobsFake) Pass(context.Context) error { return f.rec("purge deleted") }

func (f *jobsFake) Stream(_ context.Context, in workapp.AttemptInput) workdomain.Outcome {
	if err := f.rec("stream %s", in.Key); err != nil {
		return workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: true}
	}
	return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
}

func (f *jobsFake) Fire(_ context.Context, in workapp.AttemptInput) workdomain.Outcome {
	if err := f.rec("fire %s", in.Key); err != nil {
		return workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: true}
	}
	return workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
}
func (f *jobsFake) Terminated(_ context.Context, _ store.Tx, id monitordomain.ID, dead bool) error {
	return f.rec("terminated %s %t", id, dead)
}

func (f *jobsFake) Purge(context.Context) error { return f.rec("purge ended monitors") }

func (f *jobsFake) PurgeEnded(_ context.Context, _ time.Time, limit int) (execapp.Purged, error) {
	return execapp.Purged{}, f.rec("purge %d", limit)
}

// reclaims is the files.reclaim use case of a jobsFake.
type reclaims struct{ *jobsFake }

func (f reclaims) Do(_ context.Context, o kernel.OwnerID, id filesdomain.ObjectID, st filesapp.Stage) (time.Time, error) {
	return f.again, f.rec("reclaim %s %s %s", o, id, st)
}

func (f *jobsFake) jobs() wire.Jobs {
	return wire.Jobs{Attempts: f, Wakes: f, Await: f, Questions: f, Purger: f, Reclaim: reclaims{f}, Purge: f, Monitor: f}
}

func registry(t *testing.T, j wire.Jobs, exclude ...string) *workapp.Registry {
	t.Helper()
	reg := workapp.NewRegistry()
	if err := wire.RegisterKinds(reg, j, exclude); err != nil {
		t.Fatal(err)
	}
	return reg
}
