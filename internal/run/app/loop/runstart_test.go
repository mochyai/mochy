package loop_test

import (
	"context"
	"slices"
	"sync/atomic"
	"testing"

	"github.com/mochyai/mochy/internal/inject"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
)

// countingReminders is reminders that counts its first-of-run calls and
// runs hook on each.
type countingReminders struct {
	firsts atomic.Int32
	hook   func()
}

func (c *countingReminders) Contribute(ctx context.Context, r inject.Req) ([]wire.Node, error) {
	if r.FirstOfRun {
		c.firsts.Add(1)
		if c.hook != nil {
			c.hook()
		}
	}
	return reminders{}.Contribute(ctx, r)
}

// A run with no queued input (such as continue and regenerate) still appends
// its run-start reminder in place at the tail before its first model call.
func TestRunWithoutInputAppendsReminderInPlace(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "done", stop: "stop"})
		c := &countingReminders{}
		h.contrib = []inject.Contributor{c}
		h.mustDrive(app.Ended)
		got := render(h.model.input(0))
		if want := []string{"user:hello", "developer:reminder r1"}; !slices.Equal(got, want) {
			t.Fatalf("first request = %v, want %v", got, want)
		}
		if n := c.firsts.Load(); n != 1 {
			t.Fatalf("injectors called %d times for the run, want 1", n)
		}
	})
}

// Injectors are called once per run, however many boundaries claim before
// the first round, and a retried claim reuses what they gave.
func TestInjectorsCalledOncePerRun(t *testing.T) {
	t.Parallel()
	harnessesBoth(t, func(t *testing.T, newHarness harnessFactory) {
		tests := []struct {
			name  string
			setup func(h *harness, c *countingReminders)
		}{
			{"second claim before the first round", func(h *harness, c *countingReminders) {
				h.mem.AddInput("a", 1)
				c.hook = func() {
					if c.firsts.Load() == 1 {
						h.mem.AddInput("b", 2)
					}
				}
			}},
			{"boundary commit retried after inputs changed", func(h *harness, _ *countingReminders) {
				// No queued input initially; Tx #2 is CommitBoundary for the
				// contributor's reminder and hits a concurrent ErrInputsChanged.
				var failed atomic.Bool
				h.db = hookTx(func(n int) error {
					if n == 2 && failed.CompareAndSwap(false, true) {
						return app.ErrInputsChanged
					}
					return nil
				})
			}},
			{"claim retried after inputs changed", func(h *harness, _ *countingReminders) {
				h.mem.AddInput("a", 1)
				// The first claim (the write after OpenStream) meets a newly
				// queued item.
				var failed atomic.Bool
				h.db = hookTx(func(n int) error {
					if n == 2 && failed.CompareAndSwap(false, true) {
						return app.ErrInputsChanged
					}
					return nil
				})
			}},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				t.Parallel()
				h := newHarness(t, turn{text: "done", stop: "stop"})
				c := &countingReminders{}
				h.contrib = []inject.Contributor{c}
				tt.setup(h, c)
				h.mustDrive(app.Ended)
				if n := c.firsts.Load(); n != 1 {
					t.Fatalf("injectors called %d times for the run, want 1", n)
				}
				reminders := 0
				for _, m := range h.model.input(0) {
					if m.Content == "reminder r1" {
						reminders++
					}
				}
				if reminders != 1 {
					t.Fatalf("first request %v holds %d reminders, want 1", render(h.model.input(0)), reminders)
				}
				if got := render(h.model.input(0)); got[len(got)-1] != "developer:reminder r1" {
					t.Fatalf("first request = %v, want the reminder appended in place at the tail", got)
				}
			})
		}
	})
}

// A later attempt of a run that has a node on the path does not call the
// injectors again.
func TestLaterAttemptDoesNotInjectAgain(t *testing.T) {
	t.Parallel()
	harnesses(t, func(t *testing.T, newHarness harnessFactory) {
		h := newHarness(t, turn{text: "first", stop: "stop"})
		c := &countingReminders{}
		h.contrib = []inject.Contributor{c}
		h.mustDrive(app.Ended)
		h.mem.AddInput("more", 5)
		h.model.turns = []turn{{text: "second", stop: "stop"}}
		h.mustDrive(app.Ended)
		if n := c.firsts.Load(); n != 1 {
			t.Fatalf("injectors called %d times for the run, want 1", n)
		}
	})
}
