package worker_test

import (
	"slices"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/memory/worker"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func TestKindsSpec(t *testing.T) {
	const week = 7 * 24 * time.Hour
	drainSpec := workdomain.KindSpec{MaxAttempts: 2, Timeout: 2 * time.Minute, Retention: week,
		Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}}
	want := map[workdomain.KindName]workdomain.KindSpec{
		app.KindPostRun: {MaxAttempts: 5, Timeout: 2 * time.Minute, Retention: week,
			Backoff: workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: time.Minute}},
		app.KindRefresh: {MaxAttempts: 5, Timeout: 2 * time.Minute, Retention: week,
			Backoff: workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: time.Minute}},
		app.KindMaintain: {MaxAttempts: 3, Timeout: 5 * time.Minute, Retention: week,
			Backoff: workdomain.BackoffPolicy{Base: 5 * time.Second, Cap: time.Minute}},
		app.KindCleanup: {MaxAttempts: 3, Timeout: 2 * time.Minute, Retention: week,
			Backoff: workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute}},
		app.KindResetSweep: {MaxAttempts: 5, Timeout: 5 * time.Minute, Retention: week,
			Backoff: workdomain.BackoffPolicy{Base: 2 * time.Second, Cap: time.Minute}},
		app.KindReset:       drainSpec,
		app.KindGenerate:    drainSpec,
		app.KindStage1:      drainSpec,
		app.KindConsolidate: drainSpec,
	}
	regs := worker.Kinds(nil)
	if len(regs) != len(want) {
		t.Fatalf("%d kinds registered; want %d", len(regs), len(want))
	}
	for _, r := range regs {
		spec, ok := want[r.Name]
		if !ok {
			t.Errorf("unexpected kind %s", r.Name)
			continue
		}
		if r.Spec.MaxAttempts != spec.MaxAttempts || r.Spec.Timeout != spec.Timeout || r.Spec.Retention != spec.Retention ||
			r.Spec.Backoff != spec.Backoff || r.Spec.KeepKey || r.Spec.FenceKey != nil {
			t.Errorf("%s: spec %+v; want %+v", r.Name, r.Spec, spec)
		}
		if err := workdomain.ValidateSpec(r.Spec); err != nil {
			t.Errorf("%s: %v", r.Name, err)
		}
		if r.MaxConcurrent != workapp.Unbounded || r.Handler == nil {
			t.Errorf("%s: MaxConcurrent %d, handler %v", r.Name, r.MaxConcurrent, r.Handler)
		}
	}
}

func TestTerminalHooks(t *testing.T) {
	got := worker.Terminal(nil)
	var kinds []string
	for k, fn := range got {
		if fn == nil {
			t.Errorf("%s: nil hook", k)
		}
		kinds = append(kinds, string(k))
	}
	slices.Sort(kinds)
	want := []string{string(app.KindMaintain), string(app.KindReset), string(app.KindResetSweep)}
	if !slices.Equal(kinds, want) {
		t.Fatalf("hooks for %v; want %v", kinds, want)
	}
}
