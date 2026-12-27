package worker_test

import (
	"context"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/execution/job"
	"github.com/mochyai/mochy/internal/execution/worker"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var errBoom = errors.New("boom")

// uses records the purges asked for and answers with err.
type uses struct {
	calls []string
	err   error
}

func (u *uses) PurgeEnded(_ context.Context, _ time.Time, limit int) (app.Purged, error) {
	u.calls = append(u.calls, "purge")
	if limit != app.PurgeBatch {
		return app.Purged{}, errors.New("limit is not the batch")
	}
	return app.Purged{}, u.err
}

func registration(t *testing.T, u *uses, name workdomain.KindName) workapp.KindReg {
	t.Helper()
	for _, r := range worker.Kinds(u, logicalclock.New(time.Now())) {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("%s not registered", name)
	return workapp.KindReg{}
}

// TestKindsSpecs: execution.purge is the old purgePolicy and keeps its minute key after
// the link ends, so a process joining late meets the chain's own link.
func TestKindsSpecs(t *testing.T) {
	regs := worker.Kinds(&uses{}, logicalclock.New(time.Now()))
	var names []workdomain.KindName
	for _, r := range regs {
		names = append(names, r.Name)
	}
	if want := []workdomain.KindName{job.PurgeKind}; !slices.Equal(names, want) {
		t.Fatalf("kinds = %v, want %v", names, want)
	}
	purge := workdomain.KindSpec{MaxAttempts: 5, Timeout: 30 * time.Second, Retention: time.Hour, KeepKey: true,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	for _, c := range []struct {
		reg  workapp.KindReg
		spec workdomain.KindSpec
		max  int
	}{{regs[0], purge, 1}} {
		if !reflect.DeepEqual(c.reg.Spec, c.spec) || c.reg.MaxConcurrent != c.max {
			t.Errorf("%s = %+v max %d, want %+v max %d", c.reg.Name, c.reg.Spec, c.reg.MaxConcurrent, c.spec, c.max)
		}
	}
}

// TestKindsHandlers: a store error retries; a payload that does not
// decode is final.
func TestKindsHandlers(t *testing.T) {
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	failed := func(retry bool) workdomain.Outcome {
		return workdomain.Outcome{Kind: workdomain.OutcomeFailed, Retryable: retry, Class: "error"}
	}
	ok := workdomain.Outcome{Kind: workdomain.OutcomeSucceeded}
	for _, c := range []struct {
		name    string
		kind    workdomain.KindName
		payload []byte
		err     error
		calls   []string
		want    workdomain.Outcome
	}{
		{"purge", job.PurgeKind, job.PurgePayload(t0), nil, []string{"purge"}, ok},
		{"purge store error retries", job.PurgeKind, job.PurgePayload(t0), errBoom, []string{"purge"}, failed(true)},
		{"purge bad payload is final", job.PurgeKind, []byte("soon"), nil, nil, failed(false)},
	} {
		t.Run(c.name, func(t *testing.T) {
			u := &uses{err: c.err}
			got := registration(t, u, c.kind).Handler.Handle(t.Context(), workapp.AttemptInput{ItemID: "i", Payload: c.payload})
			if !reflect.DeepEqual(got, c.want) || !slices.Equal(u.calls, c.calls) {
				t.Errorf("outcome = %+v calls %q, want %+v calls %q", got, u.calls, c.want, c.calls)
			}
		})
	}
}
