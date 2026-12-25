package wiretest

import (
	"errors"
	"fmt"
	"slices"
	"testing"

	captureworker "github.com/mochyai/mochy/internal/capture/worker"
	"github.com/mochyai/mochy/internal/execution/job"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/host/wire"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxworker "github.com/mochyai/mochy/internal/inbox/worker"
	monitordomain "github.com/mochyai/mochy/internal/monitor/domain"
	monitorworker "github.com/mochyai/mochy/internal/monitor/worker"
	runapp "github.com/mochyai/mochy/internal/run/app"
	runworker "github.com/mochyai/mochy/internal/run/worker"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func TestRegisterKindsRegistersEveryKind(t *testing.T) {
	t.Parallel()
	reg := registry(t, (&jobsFake{}).jobs())
	want := []workdomain.KindName{inboxapp.KindQuestionTimeout, inboxworker.KindPurge,
		runapp.KindAttempt, runapp.KindWake, toolsapp.KindAwait, toolsapp.KindAwaitLocal, workapp.PurgeKind, job.PurgeKind, filesapp.KindReclaim,
		captureworker.SweepKind, runworker.PurgeKind, monitordomain.KindFire, monitordomain.KindStream, monitorworker.PurgeKind}
	slices.Sort(want)
	if got := reg.Names(); !slices.Equal(got, want) {
		t.Fatalf("kinds = %v, want %v", got, want)
	}
	if err := wire.RegisterKinds(reg, (&jobsFake{}).jobs(), nil); err == nil {
		t.Fatal("registering twice succeeded")
	}
}

func TestRegisterKindsExclude(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		exclude []string
		gone    []workdomain.KindName
	}{
		{nil, nil},
		{[]string{string(inboxapp.KindQuestionTimeout)}, []workdomain.KindName{inboxapp.KindQuestionTimeout}},
		{[]string{"run.*"}, []workdomain.KindName{runapp.KindAttempt, runapp.KindWake, inboxapp.KindQuestionTimeout}},
		{[]string{"memory.*"}, nil},
		{[]string{"capture.*"}, []workdomain.KindName{captureworker.SweepKind}},
		{[]string{"inbox.*"}, []workdomain.KindName{inboxworker.KindPurge}},
		{[]string{"monitor.*"}, []workdomain.KindName{monitordomain.KindFire, monitordomain.KindStream, monitorworker.PurgeKind}},
	} {
		t.Run(fmt.Sprint(c.exclude), func(t *testing.T) {
			all := len(registry(t, (&jobsFake{}).jobs()).Names())
			reg := registry(t, (&jobsFake{}).jobs(), c.exclude...)
			if got := all - len(reg.Names()); got != len(c.gone) {
				t.Fatalf("excluded %d kinds, want %v", got, c.gone)
			}
			for _, g := range c.gone {
				if _, err := reg.Lookup(g); !errors.Is(err, workdomain.ErrUnknownKind) {
					t.Errorf("%s still registered", g)
				}
			}
		})
	}
}
