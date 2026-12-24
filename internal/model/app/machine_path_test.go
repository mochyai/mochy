package app

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
)

// onMachine moves the given channels to send from machine m.
func (e *bindEnv) onMachine(m kernel.MachineID, chans ...domain.ChannelID) {
	for _, id := range chans {
		s := e.routes.chans[id]
		s.Location = domain.Location{Kind: egress.LocationMachine, Machine: m}
		e.routes.chans[id] = s
	}
}

// An offline computer is skipped when the route is resolved, matching the
// route preview: the next channel serves at once, nothing is retried or
// blamed, and no fallback is emitted.
func TestMachineUnavailableFallsToNextCandidate(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.onMachine("m1", "a")
	e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
	preview, err := e.router.Preview(t.Context(), owner, "m1", "", "")
	if err != nil || len(preview.Candidates) != 1 || preview.Candidates[0].Channel != "b" ||
		len(preview.Hops) != 2 || preview.Hops[0].Available || preview.Hops[0].Reason != domain.SkipMachineUnavailable {
		t.Fatalf("preview = %+v, err = %v", preview, err)
	}
	e.sender.readies = 0
	var log noticeLog
	reply, err := e.run(t, &log, true)
	retries, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || !slices.Equal(e.sender.channels(), []string{"b"}) {
		t.Fatalf("err=%v reply=%q sent=%v", err, reply, e.sender.channels())
	}
	if len(retries) != 0 || len(fallbacks) != 0 {
		t.Fatalf("retries=%d fallbacks=%+v", len(retries), fallbacks)
	}
	// One Ready check per distinct location during Bind (m1 and server).
	if e.sender.readies != 2 {
		t.Fatalf("readies = %d, want 2", e.sender.readies)
	}
	if !slices.Equal(e.usage.events, []string{"begin:b", "finish:b:ok"}) {
		t.Fatalf("usage = %v: the skipped computer opened no usage row", e.usage.events)
	}
	if marks := e.states.markLog(); len(marks) != 0 {
		t.Fatalf("health marks = %v: a skipped computer is not blamed", marks)
	}
}

// A computer that was ready at Bind and goes offline before sending is still
// retried, each attempt asking it again and sending nothing; then the call
// moves to the next channel with reason machine_unavailable, unblamed.
func TestMachineUnavailableMidRunFallsToNextCandidate(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.onMachine("m1", "a")
	var log noticeLog
	e.spec.Notices = &log
	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
	switches := 0
	reply, err := agentRun(t, b, true, &switches)
	retries, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || !slices.Equal(e.sender.channels(), []string{"b"}) {
		t.Fatalf("err=%v reply=%q sent=%v", err, reply, e.sender.channels())
	}
	if len(retries) != 0 || len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") ||
		fallbacks[0].Reason != domain.ReasonMachineUnavailable {
		t.Fatalf("retries=%d fallbacks=%+v", len(retries), fallbacks)
	}
	// Two Ready checks during Bind (m1 and server), plus one per failed attempt on cold a.
	if want := domain.FastRetries + 3; e.sender.readies != want {
		t.Fatalf("readies = %d, want %d", e.sender.readies, want)
	}
	if !slices.Equal(e.usage.events, []string{"begin:b", "finish:b:ok"}) {
		t.Fatalf("usage = %v: the computer's attempts sent nothing", e.usage.events)
	}
	if marks := e.states.markLog(); len(marks) != 0 {
		t.Fatalf("health marks = %v: a failed path is not the channel's", marks)
	}
}

// With only offline bound computer channels, Bind refuses immediately with
// machine_unavailable without retrying or sending from the server.
func TestAllMachineChannelsFailTheRun(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.onMachine("m1", "a", "b")
	e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
	var log noticeLog
	_, err := e.run(t, &log, false)
	var ce *CallError
	if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureMachineUnavailable || ce.Stop != nil {
		t.Fatalf("err = %v", err)
	}
	retries, fallbacks := log.snapshot()
	if len(retries) != 0 || len(fallbacks) != 0 || len(e.sender.channels()) != 0 || e.sender.readies != 1 {
		t.Fatalf("retries=%d fallbacks=%+v sent=%v readies=%d", len(retries), fallbacks, e.sender.channels(), e.sender.readies)
	}
}

// With only bound computer channels, going offline mid-run exhausts retries
// on the first channel, gives up every channel on that computer together, and
// stops the run with StopAllChannels and machine_unavailable.
func TestAllMachineChannelsFailMidRunStopsRun(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.onMachine("m1", "a", "b")
	var log noticeLog
	e.spec.Notices = &log
	b, err := e.router.Bind(t.Context(), e.spec)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Release()
	e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
	switches := 0
	_, err = agentRun(t, b, false, &switches)
	var ce *CallError
	if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureMachineUnavailable || ce.Stop == nil ||
		ce.Stop.Kind != domain.StopAllChannels {
		t.Fatalf("err = %v", err)
	}
	if _, fallbacks := log.snapshot(); len(fallbacks) != 0 || len(e.sender.channels()) != 0 {
		t.Fatalf("fallbacks=%+v sent=%v", fallbacks, e.sender.channels())
	}
}

// An offline bound computer combined with non-ready/disabled channels reports
// machine_unavailable, while a disabled bound computer reports no_model_channel.
func TestNoReadyBoundMachineVsDisabledMachine(t *testing.T) {
	t.Parallel()
	t.Run("offline bound machine with disabled server", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.onMachine("m1", "a")
		e.routes.setState("b", domain.StateDisabled)
		e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
		_, err := e.router.Bind(t.Context(), e.spec)
		var ce *CallError
		if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureMachineUnavailable {
			t.Fatalf("err = %v, want machine_unavailable", err)
		}
	})
	t.Run("disabled bound machine", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.onMachine("m1", "a")
		e.routes.setState("a", domain.StateDisabled)
		e.routes.setState("b", domain.StateDisabled)
		e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
		_, err := e.router.Bind(t.Context(), e.spec)
		var ce *CallError
		if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureNoModelChannel {
			t.Fatalf("err = %v, want no_model_channel", err)
		}
	})
}

// A machine channel with no computer chosen (an imported one whose
// pairing was not) is skipped when the route is resolved, as a
// client channel is: the next channel serves at once, nothing is retried,
// asked or blamed, and no fallback is shown.
func TestUnboundMachineChannelIsSkipped(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.onMachine("", "a")
	var log noticeLog
	reply, err := e.run(t, &log, true)
	retries, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || !slices.Equal(e.sender.channels(), []string{"b"}) {
		t.Fatalf("err=%v reply=%q sent=%v", err, reply, e.sender.channels())
	}
	if len(retries) != 0 || len(fallbacks) != 0 || e.sender.readies != 1 {
		t.Fatalf("retries=%d fallbacks=%+v readies=%d", len(retries), fallbacks, e.sender.readies)
	}
	if !slices.Equal(e.usage.events, []string{"begin:b", "finish:b:ok"}) || len(e.states.markLog()) != 0 {
		t.Fatalf("usage=%v marks=%v", e.usage.events, e.states.markLog())
	}
}

// With only unbound machine channels nothing can be called: the run fails
// no_model_channel, as with only client channels, and nothing is sent.
func TestOnlyUnboundMachineChannels(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.onMachine("", "a", "b")
	_, err := e.run(t, nil, false)
	var ce *CallError
	if !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureNoModelChannel || len(e.sender.channels()) != 0 {
		t.Fatalf("err=%v sent=%v", err, e.sender.channels())
	}
}

// A computer that lost the exchange (the path's failure, not the
// upstream's) is retried, then given up with every channel it sends,
// unblamed; the server channel serves.
func TestLostComputerGivesUpItsPath(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b", "c")
	e.onMachine("m1", "a", "b")
	lost := egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
	for range domain.MaxRetries + 1 {
		e.sender.script["a"] = append(e.sender.script["a"], reply{sendErr: &lost})
	}
	var log noticeLog
	reply, err := e.run(t, &log, true)
	_, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || e.sender.count("a") != domain.FastRetries+1 || e.sender.count("b") != 0 || e.sender.count("c") != 1 {
		t.Fatalf("err=%v reply=%q sent=%v", err, reply, e.sender.channels())
	}
	if len(fallbacks) != 1 || fallbacks[0].To != ref("c") || fallbacks[0].Reason != domain.ReasonRetriesExhausted {
		t.Fatalf("fallbacks = %+v", fallbacks)
	}
	if marks := e.states.markLog(); len(marks) != 0 {
		t.Fatalf("health marks = %v", marks)
	}
	// The switch records both of the computer's channels as spent.
	if got := e.states.savedLog(); !slices.Equal(got, []string{"c/2", "c/0"}) {
		t.Fatalf("saved %v", got)
	}
}

// An upstream failure sent through the computer is the channel's, as any:
// blamed once its retries are spent.
func TestUpstreamFailureThroughTheComputerIsTheChannels(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.onMachine("m1", "a")
	e.sender.script["a"] = failing(domain.MaxRetries+1, 503, overloaded)
	if _, err := e.run(t, nil, true); err != nil {
		t.Fatal(err)
	}
	if marks := e.states.markLog(); !slices.Contains(marks, "failed a|up-a") {
		t.Fatalf("health marks = %v", marks)
	}
}

// A stop while the computer is being asked is the stop, not the computer's
// failure: during Bind it returns the cancel error instead of classifying the
// computer offline, and mid-run nothing is retried or given up.
func TestStopDuringTheComputerCheckIsTheStop(t *testing.T) {
	t.Parallel()
	t.Run("during bind", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.onMachine("m1", "a")
		ctx, cancel := context.WithCancel(context.Background())
		e.sender.onReady = cancel
		e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
		_, err := e.router.Bind(ctx, e.spec)
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
		var ce *CallError
		if errors.As(err, &ce) {
			t.Fatalf("stop surfaced as CallError: %v", ce)
		}
	})
	t.Run("during attempt", func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.onMachine("m1", "a")
		ctx, cancel := context.WithCancel(context.Background())
		b, err := e.router.Bind(ctx, e.spec)
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		e.sender.onReady = cancel
		e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
		if _, err := b.Model.Generate(ctx, nil); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want the stop", err)
		}
		if b.Failover.ShouldFailover(ctx, nil, err) {
			t.Fatal("a stop fails over")
		}
	})
}

// An un-targeted switch-now during a computer path failure skips every sibling
// channel on the same broken computer and records them spent so a later
// failover cannot bounce back to that computer. Naming an explicit target
// still honors the user's choice.
func TestUntargetedSwitchDuringPathFailureSkipsMachineSiblings(t *testing.T) {
	t.Parallel()
	t.Run("during backoff after machine unavailable", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b", "c", "d")
			e.warm("a")
			e.onMachine("m1", "a", "b")
			e.router.opts.backoff = func(int) time.Duration { return time.Hour }
			e.sender.script["c"] = failing(domain.MaxRetries+1, 503, overloaded)
			switched := false
			log := &noticeLog{onRetry: func(r Retry) {
				if r.Channel.ID == "a" && !switched {
					switched = true
					if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", ""); err != nil {
						t.Errorf("SwitchNow: %v", err)
					}
				}
			}}
			e.spec.Notices = log
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			e.sender.notOK = map[egress.Location]bool{egress.LocationMachine: true}
			switches := 0
			reply, err := agentRun(t, b, true, &switches)
			_, fallbacks := log.snapshot()
			if err != nil || reply != "ok" {
				t.Fatalf("err=%v reply=%q", err, reply)
			}
			if e.sender.count("a") != 0 || e.sender.count("b") != 0 || e.sender.count("c") != domain.FastRetries+1 || e.sender.count("d") != 1 {
				t.Fatalf("sent = %v", e.sender.channels())
			}
			if len(fallbacks) != 2 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("c") || fallbacks[0].Reason != domain.ReasonSkipped ||
				fallbacks[1].From != ref("c") || fallbacks[1].To != ref("d") || fallbacks[1].Reason != domain.ReasonRetriesExhausted {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed c|up-c"}) {
				t.Fatalf("health marks = %v", marks)
			}
		})
	})

	t.Run("in-flight after executor lost", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b", "c", "d")
			e.onMachine("m1", "a", "b")
			lost := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
			e.sender.script["a"] = []reply{{sendErr: lost}, {hang: true}}
			e.sender.script["c"] = failing(domain.MaxRetries+1, 503, overloaded)
			e.sender.hung = make(chan string, 1)
			var log noticeLog
			e.spec.Notices = &log
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			type result struct {
				reply string
				err   error
			}
			done := make(chan result, 1)
			go func() {
				switches := 0
				reply, err := agentRun(t, b, true, &switches)
				done <- result{reply: reply, err: err}
			}()
			if ch := <-e.sender.hung; ch != "a" {
				t.Fatalf("hung on %q, want a", ch)
			}
			if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", ""); err != nil {
				t.Fatal(err)
			}
			res := <-done
			_, fallbacks := log.snapshot()
			if res.err != nil || res.reply != "ok" {
				t.Fatalf("err=%v reply=%q", res.err, res.reply)
			}
			if e.sender.count("a") != 2 || e.sender.count("b") != 0 || e.sender.count("c") != domain.FastRetries+1 || e.sender.count("d") != 1 {
				t.Fatalf("sent = %v", e.sender.channels())
			}
			if len(fallbacks) != 2 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("c") || fallbacks[0].Reason != domain.ReasonSkipped ||
				fallbacks[1].From != ref("c") || fallbacks[1].To != ref("d") || fallbacks[1].Reason != domain.ReasonRetriesExhausted {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed c|up-c"}) {
				t.Fatalf("health marks = %v", marks)
			}
		})
	})

	t.Run("explicit target on same machine is honored", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b", "c")
			e.onMachine("m1", "a", "b")
			lost := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
			e.sender.script["a"] = []reply{{sendErr: lost}, {hang: true}}
			e.sender.hung = make(chan string, 1)
			var log noticeLog
			e.spec.Notices = &log
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			type result struct {
				reply string
				err   error
			}
			done := make(chan result, 1)
			go func() {
				switches := 0
				reply, err := agentRun(t, b, true, &switches)
				done <- result{reply: reply, err: err}
			}()
			if ch := <-e.sender.hung; ch != "a" {
				t.Fatalf("hung on %q, want a", ch)
			}
			if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", "b"); err != nil {
				t.Fatal(err)
			}
			res := <-done
			_, fallbacks := log.snapshot()
			if res.err != nil || res.reply != "ok" || !slices.Equal(e.sender.channels(), []string{"a", "a", "b"}) {
				t.Fatalf("err=%v reply=%q sent=%v", res.err, res.reply, e.sender.channels())
			}
			if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") || fallbacks[0].Reason != domain.ReasonSkipped {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); len(marks) != 0 {
				t.Fatalf("path-failure explicit switch must not blame channel: marks = %v", marks)
			}
		})
	})

	t.Run("explicit target on same machine leaves untouched siblings available", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b", "c")
			e.onMachine("m1", "a", "b", "c")
			lost := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
			e.sender.script["a"] = []reply{{sendErr: lost}, {hang: true}}
			e.sender.script["b"] = failing(domain.MaxRetries+1, 503, overloaded)
			e.sender.hung = make(chan string, 1)
			var log noticeLog
			e.spec.Notices = &log
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			type result struct {
				reply string
				err   error
			}
			done := make(chan result, 1)
			go func() {
				switches := 0
				reply, err := agentRun(t, b, true, &switches)
				done <- result{reply: reply, err: err}
			}()
			if ch := <-e.sender.hung; ch != "a" {
				t.Fatalf("hung on %q, want a", ch)
			}
			if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", "b"); err != nil {
				t.Fatal(err)
			}
			res := <-done
			_, fallbacks := log.snapshot()
			if res.err != nil || res.reply != "ok" {
				t.Fatalf("err=%v reply=%q sent=%v", res.err, res.reply, e.sender.channels())
			}
			if e.sender.count("a") != 2 || e.sender.count("b") != domain.MaxRetries+1 || e.sender.count("c") != 1 {
				t.Fatalf("sent = %v", e.sender.channels())
			}
			if len(fallbacks) != 2 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") || fallbacks[0].Reason != domain.ReasonSkipped ||
				fallbacks[1].From != ref("b") || fallbacks[1].To != ref("c") || fallbacks[1].Reason != domain.ReasonRetriesExhausted {
				t.Fatalf("fallbacks = %+v", fallbacks)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed b|up-b"}) {
				t.Fatalf("health marks = %v, want only b blamed", marks)
			}
		})
	})

	t.Run("no channel outside machine stops without trying sibling", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.onMachine("m1", "a", "b")
			lost := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
			e.sender.script["a"] = []reply{{sendErr: lost}, {hang: true}}
			e.sender.hung = make(chan string, 1)
			b, err := e.router.Bind(t.Context(), e.spec)
			if err != nil {
				t.Fatal(err)
			}
			defer b.Release()
			done := make(chan error, 1)
			go func() {
				switches := 0
				_, err := agentRun(t, b, true, &switches)
				done <- err
			}()
			if ch := <-e.sender.hung; ch != "a" {
				t.Fatalf("hung on %q, want a", ch)
			}
			if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", ""); err != nil {
				t.Fatal(err)
			}
			err = <-done
			var ce *CallError
			if !errors.As(err, &ce) || ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
				t.Fatalf("err = %v, want StopAllChannels", err)
			}
			if e.sender.count("b") != 0 {
				t.Fatalf("sent = %v, sibling b should not be tried", e.sender.channels())
			}
			if got := e.states.savedLog(); !slices.Equal(got, []string{"a/2"}) {
				t.Fatalf("saved = %v, want [a/2]", got)
			}
		})
	})
}

// Once a computer recovers and the channel hits an upstream error, the path
// failure memory clears so an un-targeted switch-now can move to a sibling
// channel on that same computer.
func TestRecoveredMachineUpstreamFailureClearsPathMemory(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b", "c")
		e.warm("a")
		e.onMachine("m1", "a", "b")
		e.router.opts.backoff = func(int) time.Duration { return time.Hour }
		lost := &egress.Error{Kind: egress.KindInterrupted, MaybeSent: true, Reason: egress.ReasonExecutorLost}
		e.sender.script["a"] = []reply{{sendErr: lost}, {status: 503, body: []string{overloaded}}}
		switched := false
		log := &noticeLog{onRetry: func(r Retry) {
			if r.Reason == RetryRequestFailed && !switched {
				switched = true
				if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", ""); err != nil {
					t.Errorf("SwitchNow: %v", err)
				}
			}
		}}
		reply, err := e.run(t, log, true)
		_, fallbacks := log.snapshot()
		if err != nil || reply != "ok" || !slices.Equal(e.sender.channels(), []string{"a", "a", "b"}) {
			t.Fatalf("err=%v reply=%q sent=%v", err, reply, e.sender.channels())
		}
		if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") || fallbacks[0].Reason != domain.ReasonSkipped {
			t.Fatalf("fallbacks = %+v", fallbacks)
		}
	})
}
