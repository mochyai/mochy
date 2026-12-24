package app_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/monitor/app"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// streamOf is a stream monitor following command.
func streamOf(command string) domain.Request {
	return domain.Request{Description: "follow", Prompt: "look at it", Command: &command}
}

// following is a stream attempt running in the background.
type following struct {
	// at is when it was claimed, from which its rechecks count.
	at     time.Time
	out    chan workdomain.Outcome
	yield  chan struct{}
	cancel context.CancelCauseFunc
}

// follow claims the due stream item and runs its attempt in the
// background.
func (f *fx) follow() *following {
	f.t.Helper()
	in, ok := f.claim()
	if !ok {
		f.t.Fatal("no monitor item is due")
	}
	ctx, cancel := context.WithCancelCause(f.ctx())
	a := &following{at: f.clock.Now(), out: make(chan workdomain.Outcome, 1), yield: make(chan struct{}), cancel: cancel}
	in.Yield = a.yield
	go func() { a.out <- f.attempt(ctx, in) }()
	return a
}

// following waits until a follows the output with nothing due before its
// first recheck, a minute after its claim.
func (f *fx) following(a *following) {
	f.t.Helper()
	f.waitTimer(a.at.Add(domain.StreamRecheck))
}

func (a *following) end(t *testing.T) workdomain.Outcome {
	t.Helper()
	select {
	case out := <-a.out:
		return out
	case <-time.After(20 * time.Second):
		t.Fatal("the stream attempt did not end")
		return workdomain.Outcome{}
	}
}

// noFacts drops the inbox's facts: no reader waits on them here.
type noFacts struct{}

func (noFacts) Publish(context.Context, inboxapp.Fact) error { return nil }

// take claims b's pending inbox items for a run, as a turn does.
func (f *fx) take(b kernel.BranchID) {
	f.t.Helper()
	err := f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		_, err := inboxapp.ClaimIn(ctx, f.inbox.Bind(tx, noFacts{}), b, "run-1", inboxdomain.RoundBoundary)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// outputs are the outputs of b's pending monitor notices with their keys.
func (f *fx) outputs(b kernel.BranchID) []string {
	f.t.Helper()
	var out []string
	for _, n := range f.notices(b) {
		out = append(out, string(n.Key())+"="+monitorNotice(n).Output)
	}
	return out
}

// noticeKey is the key of m's delivery that moved its cursor to cursor.
func noticeKey(m domain.Monitor, cursor int64) string {
	m.StreamOffset = cursor
	return m.StreamNoticeKey()
}

// endKey is the key of m's last notice.
func endKey(m domain.Monitor) string { return "monitor:" + string(m.ID) + ":end" }

// An attempt's first lines go once a poll finds no notice of the stream
// waiting; lines that come close together go in one notice. While it
// waits unclaimed the next lines gather and go once it is claimed; the
// exit goes at once with what is left, under the stream's end key.
func TestStreamDeliversAtThePaceItsNoticesAreTaken(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		before := f.version(tree)
		a := f.follow()
		f.following(a)
		t0 := f.clock.Now()
		f.world.emitRead(t, key, "one\n")
		f.waitTimer(t0.Add(domain.StreamPoll))
		f.to(t0.Add(150 * time.Millisecond))
		f.world.emitRead(t, key, "two\n")
		f.waitTimer(t0.Add(domain.StreamPoll))
		f.to(t0.Add(domain.StreamPoll))
		f.waitTimer(t0.Add(domain.StreamRecheck))
		if got := f.outputs(branch); !slices.Equal(got, []string{noticeKey(m, 8) + "=one\ntwo"}) {
			t.Fatalf("notices %q", got)
		}
		n := monitorNotice(f.notices(branch)[0])
		if n.Stream == nil || n.Stream.From != 0 || n.Stream.To != 8 || n.Stream.Lines != 2 || n.Fire != 1 || !f.woken(branch) {
			t.Fatalf("notice %+v", n)
		}
		if r := f.row(m.ID); r.StreamOffset != 8 || r.Fires != 1 || f.version(tree) == before {
			t.Fatalf("row %+v", r)
		}

		t1 := f.clock.Now()
		f.world.emitRead(t, key, "three\n")
		f.waitTimer(t1.Add(domain.StreamPoll))
		f.to(t1.Add(domain.StreamPoll))
		f.waitTimer(t1.Add(2 * domain.StreamPoll))
		if got := f.outputs(branch); len(got) != 1 {
			t.Fatalf("a notice went while the last one waited: %q", got)
		}
		f.take(branch)
		f.to(t1.Add(2 * domain.StreamPoll))
		f.waitTimer(t0.Add(domain.StreamRecheck))
		if got := f.outputs(branch); !slices.Equal(got, []string{noticeKey(m, 14) + "=three"}) {
			t.Fatalf("after the claim: %q", got)
		}

		f.world.emitRead(t, key, "four\n")
		f.world.finish(t, key, "five", 0)
		wantOutcome(t, a.end(t), workdomain.OutcomeSucceeded, ptr(f.clock.Now()))
		got := f.notices(branch)
		if len(got) != 2 {
			t.Fatalf("the exit waited for the claim: %d notices", len(got))
		}
		last := monitorNotice(got[1])
		if got[1].Key() != inboxdomain.IdempotencyKey(endKey(m)) || last.Status != inboxdomain.MonitorExited ||
			last.Exit == nil || *last.Exit != 0 || last.Output != "four\nfive" || last.Fire != 3 {
			t.Fatalf("the exit's notice %q %+v", got[1].Key(), last)
		}
		if r := f.row(m.ID); r.EndReason != domain.EndExited || r.StreamOffset != 23 {
			t.Fatalf("row %+v", r)
		}
		if f.world.started(key) != 1 {
			t.Fatalf("started %d times", f.world.started(key))
		}
	})
}

// A stopped stream that never printed is seen at the attempt's next
// recheck, within a minute; its process is then killed with its output
// kept a day for MonitorOutput, and only the claim after that day lets it
// go, fences its key and closes the row.
func TestStreamClosesInTwoClaims(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		a := f.follow()
		f.following(a)
		f.to(start.Add(10 * time.Second))
		stopped, err := f.svc.Stop(f.ctx(), toolReach, m.ID)
		if err != nil {
			t.Fatal(err)
		}
		f.to(start.Add(domain.StreamRecheck))
		wantOutcome(t, a.end(t), workdomain.OutcomeSucceeded, ptr(start.Add(domain.StreamRecheck)))
		if !f.world.alive(key) {
			t.Fatal("the attempt killed the process itself")
		}
		release := stopped.EndedAt.Add(domain.ListEndedWithin)
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, &release)
		if f.world.alive(key) || !f.world.has(key) || slices.Contains(f.world.calls(), "release "+string(key)) {
			t.Fatalf("the first close: %v", f.world.calls())
		}
		if r, err := f.svc.Output(f.ctx(), owner, branch, m.ID, 0, 100); err != nil || r.To != 0 {
			t.Fatalf("the output of a stopped stream: %+v, %v", r, err)
		}
		f.to(release.Add(time.Millisecond))
		f.purge()
		if f.purged(m.ID) {
			t.Fatal("the first close closed the row")
		}
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, nil)
		f.noLiveItem(m.ID)
		calls := f.world.calls()
		if i := slices.Index(calls, "release "+string(key)); i < 0 || !slices.Contains(calls[i:], "kill "+string(key)) {
			t.Fatalf("the second close did not release then fence the key: %v", calls)
		}
		if _, err := f.svc.Output(f.ctx(), owner, branch, m.ID, 0, 100); !errors.Is(err, app.ErrReleased) {
			t.Fatalf("the output a day after the end: %v", err)
		}
		if err := f.world.Start(f.ctx(), key, execenv.Cmd{Script: "follow"}); err != nil || f.world.started(key) != 1 {
			t.Fatalf("a late start after the close ran: %v, %d", err, f.world.started(key))
		}
		f.purge()
		if !f.purged(m.ID) {
			t.Fatal("the closed stream was kept")
		}
	})
}

// An attempt that ends without delivering is followed by one that reads
// on from the committed cursor: nothing is delivered twice or lost, and
// the command is not started again. While the last attempt's notice waits
// unclaimed the new one sends nothing; once it is claimed the backlog
// goes at the next poll.
func TestStreamResumesFromItsCursor(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{out: "one\n", hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		a := f.follow()
		f.waitTimer(start.Add(domain.StreamPoll))
		f.to(start.Add(domain.StreamPoll))
		f.following(a)
		f.world.emitRead(t, key, "two\npar")
		a.cancel(workapp.ErrTimedOut)
		if out := a.end(t); out.Kind != workdomain.OutcomeFailed || !out.Retryable {
			t.Fatalf("a cut-off attempt: %+v", out)
		}
		f.to(f.item(m.ID).Due())
		b := f.follow()
		at := f.clock.Now()
		f.waitTimer(at.Add(domain.StreamPoll))
		f.to(at.Add(domain.StreamPoll))
		f.waitTimer(at.Add(2 * domain.StreamPoll))
		if got := f.outputs(branch); !slices.Equal(got, []string{noticeKey(m, 4) + "=one"}) {
			t.Fatalf("sent while the last notice waited: %q", got)
		}
		f.take(branch)
		f.to(at.Add(2 * domain.StreamPoll))
		f.following(b)
		if got := f.outputs(branch); !slices.Equal(got, []string{noticeKey(m, 8) + "=two"}) {
			t.Fatalf("after the claim %q", got)
		}
		f.take(branch)
		f.world.emitRead(t, key, "tial\n")
		at = f.clock.Now()
		f.waitTimer(at.Add(domain.StreamPoll))
		f.to(at.Add(domain.StreamPoll))
		f.following(b)
		want := []string{noticeKey(m, 16) + "=partial"}
		if got := f.outputs(branch); !slices.Equal(got, want) {
			t.Fatalf("pending %q, want %q", got, want)
		}
		claimed, err := f.inbox.Claimed(f.ctx(), "run-1")
		if err != nil {
			t.Fatal(err)
		}
		var outs []string
		for _, it := range claimed {
			outs = append(outs, monitorNotice(it).Output)
		}
		if !slices.Equal(outs, []string{"one", "two"}) {
			t.Fatalf("claimed %q", outs)
		}
		if f.world.started(key) != 1 || f.row(m.ID).StreamOffset != 16 {
			t.Fatalf("started %d, cursor %d", f.world.started(key), f.row(m.ID).StreamOffset)
		}
		b.cancel(nil)
		b.end(t)
	})
}

// A holder that let its lease go commits nothing, before anyone took the
// item over as after: its lines wait in the output, and the takeover reads
// them from the cursor and delivers them once, without starting the
// command again.
func TestStreamTakeoverFencesTheOldHolder(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		in, _ := f.claim()
		in.Yield = make(chan struct{})
		out := make(chan workdomain.Outcome, 1)
		go func() { out <- f.attempt(f.ctx(), in) }()
		f.waitTimer(start.Add(domain.StreamRecheck))
		f.world.emitRead(t, key, "news\n")
		f.waitTimer(start.Add(domain.StreamPoll))
		// The lease goes while the holder's lines wait; nobody took it.
		err := f.db.InTx(f.ctx(), func(_ context.Context, tx store.Tx) error { return f.db.Leases().Release(tx, in.Lease) })
		if err != nil {
			t.Fatal(err)
		}
		f.to(start.Add(domain.StreamPoll))
		wantOutcome(t, <-out, workdomain.OutcomeYielded, nil)
		if r := f.row(m.ID); r.StreamOffset != 0 || r.Fires != 0 || len(f.notices(branch)) != 0 || !f.world.alive(key) {
			t.Fatalf("a holder that let its lease go wrote %+v", r)
		}
		taken := f.takeOver()
		b := &following{at: f.clock.Now(), out: make(chan workdomain.Outcome, 1)}
		go func() { b.out <- f.attempt(f.ctx(), taken) }()
		f.waitTimer(f.clock.Now().Add(domain.StreamPoll))
		f.to(f.clock.Now().Add(domain.StreamPoll))
		f.following(b)
		if got := f.outputs(branch); !slices.Equal(got, []string{noticeKey(m, 5) + "=news"}) || f.world.started(key) != 1 {
			t.Fatalf("after the takeover %q, started %d", got, f.world.started(key))
		}
		f.world.finish(t, key, "", 0)
		b.end(t)
	})
}

// After an hour the attempt hands its item back due now, its failures
// counted from zero; the next follows on from the same cursor.
func TestStreamReclaimsEachHour(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		a := f.follow()
		for at := start.Add(domain.StreamRecheck); at.Before(start.Add(domain.StreamAttempt)); at = at.Add(domain.StreamRecheck) {
			f.waitTimer(at)
			f.to(at)
		}
		f.waitTimer(start.Add(domain.StreamAttempt))
		f.to(start.Add(domain.StreamAttempt))
		wantOutcome(t, a.end(t), workdomain.OutcomeSucceeded, ptr(start.Add(domain.StreamAttempt)))
		if it := f.item(m.ID); it.State() != workdomain.Scheduled {
			t.Fatalf("item %v", it.State())
		}
		if r := f.row(m.ID); !r.Active() || r.StreamOffset != 0 || !f.world.alive(key) {
			t.Fatalf("row %+v", r)
		}
		b := f.follow()
		f.following(b)
		f.world.emitRead(t, key, "late\n")
		at := f.clock.Now()
		f.waitTimer(at.Add(domain.StreamPoll))
		f.to(at.Add(domain.StreamPoll))
		f.following(b)
		if got := f.outputs(branch); !slices.Equal(got, []string{noticeKey(m, 5) + "=late"}) || f.world.started(key) != 1 {
			t.Fatalf("after the hour %q, started %d", got, f.world.started(key))
		}
		close(b.yield)
		wantOutcome(t, b.end(t), workdomain.OutcomeYielded, nil)
		if !f.world.alive(key) {
			t.Fatal("a yield killed the process")
		}
	})
}

// The process's record lost while it is followed ends the stream with
// what was read and the loss.
func TestStreamEndsWhenItsProcessIsLost(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		a := f.follow()
		f.following(a)
		f.world.emitRead(t, key, "half")
		if err := f.world.Release(f.ctx(), key); err != nil {
			t.Fatal(err)
		}
		wantOutcome(t, a.end(t), workdomain.OutcomeSucceeded, ptr(f.clock.Now()))
		n := f.notices(branch)
		if len(n) != 1 || monitorNotice(n[0]).Status != inboxdomain.MonitorExited || monitorNotice(n[0]).Exit != nil ||
			monitorNotice(n[0]).Output != "half" {
			t.Fatalf("%d notices", len(n))
		}
		if r := f.row(m.ID); r.EndReason != domain.EndExited {
			t.Fatalf("ended %q", r.EndReason)
		}
	})
}

func TestStreamEndsWhenItsWorldIsGone(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", streamOf("follow")))
		f.targets.fail(envapp.ErrTargetGone)
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, ptr(start))
		n := f.notices(branch)
		if r := f.row(m.ID); r.EndReason != domain.EndEnvironmentGone || len(n) != 1 ||
			monitorNotice(n[0]).Status != inboxdomain.MonitorEnvironmentGone {
			t.Fatalf("ended %q with %d notices", r.EndReason, len(n))
		}
		wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, ptr(f.row(m.ID).EndedAt.Add(domain.ListEndedWithin)))
	})
}

func TestStreamResumesAfterSandboxUnlock(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{})
		m := f.create(f.in("c1", streamOf("follow")))
		f.targets.fail(envapp.ErrSandboxLocked)
		for range 21 {
			next := f.clock.Now().Add(machinedomain.OfflineRetry)
			wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, &next)
			f.to(next)
		}
		key := domain.StreamKey(m.ID)
		if !f.row(m.ID).Active() || f.world.started(key) != 0 {
			t.Fatal("locked stream ran or ended")
		}
		f.targets.fail(nil)
		f.fire()
		if f.world.started(key) != 1 {
			t.Fatal("stream did not resume")
		}
	})
}

// An offline machine is asked again later at no cost of a retry; a stop
// meanwhile keeps the release for the machine's connection.
func TestStreamWhileOffline(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		m := f.create(f.in("c1", streamOf("follow")))
		f.targets.fail(errOffline)
		for k := 1; k <= 3; k++ {
			retry := f.clock.Now().Add(machinedomain.OfflineRetry)
			wantOutcome(t, f.fire(), workdomain.OutcomeSucceeded, &retry)
			f.to(retry)
		}
		if r := f.row(m.ID); !r.Active() {
			t.Fatalf("ended %q", r.EndReason)
		}
		if _, err := f.svc.Stop(f.ctx(), toolReach, m.ID); err != nil {
			t.Fatal(err)
		}
		f.fire()
		if keys := f.defers.keys(); !slices.Equal(keys, []execenv.StartKey{domain.StreamKey(m.ID)}) {
			t.Fatalf("kept releases %v", keys)
		}
	})
}

// A stream with an expiry ends quietly at it, its process killed by the
// claim after.
func TestStreamEndsAtItsExpiry(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{hang: true})
		req := streamOf("follow")
		req.ExpiresInMS = ptr(int64(90 * time.Second / time.Millisecond))
		m := f.create(f.in("c1", req))
		key := domain.StreamKey(m.ID)
		a := f.follow()
		f.following(a)
		f.to(start.Add(domain.StreamRecheck))
		f.waitTimer(start.Add(90 * time.Second))
		f.to(start.Add(90 * time.Second))
		wantOutcome(t, a.end(t), workdomain.OutcomeSucceeded, ptr(start.Add(90*time.Second)))
		if r := f.row(m.ID); r.EndReason != domain.EndExpired || len(f.notices(branch)) != 0 {
			t.Fatalf("ended %q", r.EndReason)
		}
		f.fire()
		if f.world.alive(key) {
			t.Fatal("the expired stream's process runs on")
		}
	})
}

// A delete of the branch ends the stream at the attempt's next recheck
// when it is quiet, and at the delivery it came before when lines wait;
// no notice goes into the deleted conversation.
func TestStreamEndsWhenItsBranchIsDeleted(t *testing.T) {
	for name, busy := range map[string]bool{"quiet": false, "with lines waiting": true} {
		t.Run(name, func(t *testing.T) {
			both(t, func(t *testing.T, f *fx) {
				f.subAgent("t2", "b2")
				f.world.script("follow", run{hang: true})
				in := f.in("s1", streamOf("follow"))
				in.Branch, in.Tree = "b2", "t2"
				m := f.create(in)
				key := domain.StreamKey(m.ID)
				a := f.follow()
				f.following(a)
				at := start.Add(domain.StreamRecheck)
				if busy {
					f.world.emitRead(t, key, "news\n")
					at = start.Add(domain.StreamPoll)
					f.waitTimer(at)
				}
				f.deleteBranch(branch)
				f.to(at)
				wantOutcome(t, a.end(t), workdomain.OutcomeSucceeded, &at)
				if r := f.row(m.ID); r.EndReason != domain.EndBranchDeleted || r.Fires != 0 || r.StreamOffset != 0 {
					t.Fatalf("row %+v", r)
				}
				if n := f.notices("b2"); len(n) != 0 || f.woken("b2") {
					t.Fatalf("%d notices into the deleted conversation", len(n))
				}
				f.fire()
				if f.world.alive(key) {
					t.Fatal("the stream's process runs on")
				}
			})
		})
	}
}

// Lines past what a notice carries are skipped from the oldest, and
// output rotated away before it was read is reported lost before them,
// with the line it cut into; the notice gives the range MonitorOutput
// reads the skipped lines from.
func TestStreamReportsWhatItSkipped(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		var out strings.Builder
		for i := range 400 {
			fmt.Fprintf(&out, "line %03d\n", i)
		}
		f.world.script("follow", run{out: out.String(), hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		f.world.startHook = func(k execenv.StartKey, start func() error) error {
			err := start()
			f.world.rotate(k, 900)
			return err
		}
		a := f.follow()
		f.waitTimer(start.Add(domain.StreamPoll))
		f.to(start.Add(domain.StreamPoll))
		f.following(a)
		n := f.notices(branch)
		if len(n) != 1 {
			t.Fatalf("%d notices", len(n))
		}
		got := monitorNotice(n[0])
		lines := strings.Split(got.Output, "\n")
		lost, held := inboxdomain.MonitorLost{From: 0, To: 909}, inboxdomain.MonitorHeld{Lines: 99, From: 909, To: 1800}
		if len(lines) != domain.BucketLines || lines[0] != "line 200" || got.Stream.Lost == nil || *got.Stream.Lost != lost ||
			got.Stream.Held == nil || *got.Stream.Held != held {
			t.Fatalf("%d lines from %q, lost %+v, held %+v", len(lines), lines[0], got.Stream.Lost, got.Stream.Held)
		}
		r, err := f.svc.Output(f.ctx(), owner, branch, m.ID, 0, 18)
		if err != nil || r.Rotated != 900 || r.From != 900 || r.To != 918 || r.Text != "line 100\nline 101\n" {
			t.Fatalf("a read from the rotated start: %+v, %v", r, err)
		}
		a.cancel(nil)
		a.end(t)
	})
}

// MonitorOutput reads the owner's stream from an offset, whole characters
// only, returns at the end of the output without waiting for more, and
// refuses a monitor that is not a stream or not the owner's. A stream
// that has not started has no output yet; one whose record is a fence
// was let go. A character a segment's end cuts is read on past it, and a
// bound too small for one character is refused.
func TestStreamOutput(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.world.script("follow", run{out: "h\u00e9llo\nworld\n", hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		read := func(from int64, max int) app.OutputRead {
			t.Helper()
			r, err := f.svc.Output(f.ctx(), owner, branch, m.ID, from, max)
			if err != nil {
				t.Fatal(err)
			}
			return r
		}
		if r := read(5, 100); r.Text != "" || r.From != 5 || r.To != 5 {
			t.Fatalf("before the start: %+v", r)
		}
		if err := f.world.Start(f.ctx(), key, execenv.Cmd{Script: "follow"}); err != nil {
			t.Fatal(err)
		}
		if r := read(0, 100); r.Text != "h\u00e9llo\nworld\n" || r.From != 0 || r.To != 13 || r.Rotated != 0 {
			t.Fatalf("all of it: %+v", r)
		}
		if r := read(0, 2); r.Text != "h" || r.To != 1 {
			t.Fatalf("a read cut inside a character: %+v", r)
		}
		if _, err := f.svc.Output(f.ctx(), owner, branch, m.ID, 1, 1); !errors.Is(err, app.ErrReadTooSmall) {
			t.Fatalf("a bound short of one character: %v", err)
		}
		f.world.seg = 2
		if r := read(1, 100); r.Text != "\u00e9l" || r.From != 1 || r.To != 4 {
			t.Fatalf("a character across a segment's end: %+v", r)
		}
		f.world.seg = 0
		done := make(chan app.OutputRead, 1)
		go func() { done <- read(13, 100) }()
		f.world.waitRead(t, key)
		f.to(start.Add(domain.OutputWait))
		if r := <-done; r.Text != "" || r.From != 13 || r.To != 13 {
			t.Fatalf("at the end: %+v", r)
		}
		if _, err := f.svc.Output(f.ctx(), "o2", branch, m.ID, 0, 100); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("another owner read it: %v", err)
		}
		clock := f.create(f.in("c2", every(everyTenMin, "")))
		if _, err := f.svc.Output(f.ctx(), owner, branch, clock.ID, 0, 100); !errors.Is(err, app.ErrNotStream) {
			t.Fatalf("a clock monitor's output: %v", err)
		}
		fenced := f.create(f.in("c3", streamOf("follow")))
		if err := f.world.Kill(f.ctx(), domain.StreamKey(fenced.ID), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := f.svc.Output(f.ctx(), owner, branch, fenced.ID, 0, 100); !errors.Is(err, app.ErrReleased) {
			t.Fatalf("a fenced record: %v", err)
		}
		f.targets.fail(errOffline)
		if _, err := f.svc.Output(f.ctx(), owner, branch, m.ID, 0, 100); !errors.Is(err, execenv.ErrOffline) {
			t.Fatalf("offline: %v", err)
		}
		f.targets.fail(envapp.ErrTargetGone)
		if _, err := f.svc.Output(f.ctx(), owner, branch, m.ID, 0, 100); !errors.Is(err, envapp.ErrTargetGone) {
			t.Fatalf("a world that is gone: %v", err)
		}
	})
}

// A stream whose item went Dead ends failed, and its process is let go
// once that commits, on a context of its own: the world's opening reads
// the store, which the hook's Tx context would refuse. Its output is gone
// with it, and the closed row says so.
func TestStreamDeadItemReleasesItsProcess(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.targets.db = f.db
		f.world.script("follow", run{hang: true})
		m := f.create(f.in("c1", streamOf("follow")))
		key := domain.StreamKey(m.ID)
		if err := f.world.Start(f.ctx(), key, execenv.Cmd{Script: "follow"}); err != nil {
			t.Fatal(err)
		}
		err := f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
			return f.svc.Terminated(ctx, tx, m.ID, true)
		})
		if err != nil {
			t.Fatal(err)
		}
		if r := f.row(m.ID); r.EndReason != domain.EndFailed {
			t.Fatalf("ended %q", r.EndReason)
		}
		calls := f.world.calls()
		if i := slices.Index(calls, "release "+string(key)); i < 0 || !slices.Contains(calls[i:], "kill "+string(key)) {
			t.Fatalf("calls %v", calls)
		}
		if _, err := f.svc.Output(f.ctx(), owner, branch, m.ID, 0, 100); !errors.Is(err, app.ErrReleased) {
			t.Fatalf("the output of a dead stream: %v", err)
		}
	})
}
