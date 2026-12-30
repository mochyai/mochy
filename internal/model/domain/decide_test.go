package domain

import (
	"testing"
	"time"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
)

// spend fails one channel's calls with f until Decide gives it up, and
// returns how many calls it took and the last decision.
func spend(t *testing.T, f Failure, ch Chain) (int, Decision) {
	t.Helper()
	for n := 1; n <= 20; n++ {
		ch.Calls = n
		d := Decide(f, ch)
		if d.Verdict != Retry {
			return n, d
		}
	}
	t.Fatal("the channel never gave up")
	return 0, Decision{}
}

// Old TestSeriesErrorClasses: what cannot change by retrying moves on at
// once; transient failures get the full budget while upstream refusals are
// capped at FastRetries silent attempts; a stop, a request that cannot be
// built and a request too long for the window end the call.
func TestDecideErrorClasses(t *testing.T) {
	auto := Chain{Budget: MaxRetries, Next: true}
	for _, c := range []struct {
		name  string
		f     Failure
		calls int // until the channel gives up; 0: the call ends at once
		quiet bool
	}{
		{"overloaded", Failure{Class: FailUnavailable}, 11, false},
		{"relayed no balance", Failure{Class: FailQuota}, 3, true},
		{"relayed banned", Failure{Class: FailAuth}, 3, true},
		{"rate limited", Failure{Class: FailRateLimited}, 11, false},
		{"plain 400", Failure{Class: FailBadRequest}, 3, true},
		{"image link", Failure{Class: FailBadRequest, LinkRefused: true}, 3, true},
		{"content filtered", Failure{Class: FailContentFiltered}, 3, true},
		{"interrupted", Failure{Class: FailInterrupted}, 11, false},
		{"undecryptable key", Failure{Class: FailUnavailable, Setup: ReasonDecryptFailed}, 1, false},
		{"client not built", Failure{Class: FailUnavailable, Setup: ReasonModelCreateFailed}, 1, false},
		{"balance used up", Failure{Class: FailUnavailable, Setup: ReasonCreditsExhausted}, 1, false},
		{"address on a private network", Failure{Class: FailUnavailable, Setup: ReasonPrivateNetwork}, 1, false},
		{"run stopped", Failure{Class: FailCanceled}, 0, false},
		{"request not buildable", Failure{Class: FailBadRequest, Local: true}, 0, false},
		{"context too long", Failure{Class: FailContextOverflow}, 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			if c.calls == 0 {
				if d := Decide(c.f, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != End || d.Blame {
					t.Fatalf("decision %+v, want End", d)
				}
				return
			}
			n, d := spend(t, c.f, auto)
			if n != c.calls || d.Verdict != Switch {
				t.Fatalf("gave up after %d calls with %+v, want %d and Switch", n, d, c.calls)
			}
			want := ReasonRetriesExhausted
			if c.f.Setup != "" {
				want = c.f.Setup
			}
			if d.Reason != want || !d.Blame {
				t.Fatalf("decision %+v, want reason %s and blame", d, want)
			}
			if r := Decide(c.f, Chain{Calls: 1, Budget: MaxRetries, Next: true}); c.calls > 1 && (r.Inline != c.f.LinkRefused || r.Quiet != c.quiet) {
				t.Fatalf("retry %+v: inline=%v want %v, quiet=%v want %v", r, r.Inline, c.f.LinkRefused, r.Quiet, c.quiet)
			}
		})
	}
}

func TestDecideRefusalCapMixedAndExemptions(t *testing.T) {
	// Mixed sequence: 503, 503, then 401 (Calls=3) switches immediately.
	if d := Decide(Failure{Class: FailAuth}, Chain{Calls: 3, Budget: MaxRetries, Next: true}); d.Verdict != Switch || !d.Blame || d.Reason != ReasonRetriesExhausted {
		t.Fatalf("503,503,401 -> %+v, want Switch", d)
	}
	// Mixed sequence: 401 (Calls=1) is quiet retry, then 503 (Calls=2) keeps full budget and is visible.
	if d := Decide(Failure{Class: FailAuth}, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Retry || !d.Quiet {
		t.Fatalf("401 call 1 -> %+v, want Retry Quiet=true", d)
	}
	if d := Decide(Failure{Class: FailUnavailable}, Chain{Calls: 2, Budget: MaxRetries, Next: true}); d.Verdict != Retry || d.Quiet {
		t.Fatalf("401 then 503 call 2 -> %+v, want Retry Quiet=false", d)
	}
	// Probing budget (1) stays tighter than FastRetries (2).
	if d := Decide(Failure{Class: FailQuota}, Chain{Calls: 2, Budget: SuspectRetries, Next: true, Quiet: true}); d.Verdict != Switch {
		t.Fatalf("probing + refusal call 2 -> %+v, want Switch", d)
	}
	// Chain.Quiet propagates to transient retries (cold/probing).
	if d := Decide(Failure{Class: FailUnavailable}, Chain{Calls: 1, Budget: FastRetries, Next: true, Quiet: true}); d.Verdict != Retry || !d.Quiet {
		t.Fatalf("quiet transient -> %+v, want Retry Quiet=true", d)
	}
	// Path and Infra failures are exempt from the refusal cap and forced silence.
	if d := Decide(Failure{Class: FailAuth, Path: ReasonMachineUnavailable}, Chain{Calls: FastRetries + 1, Budget: MaxRetries, Next: true}); d.Verdict != Retry || d.Quiet {
		t.Fatalf("path failure with refusal class -> %+v, want visible Retry", d)
	}
	if d := Decide(Failure{Class: FailBadRequest, Infra: true}, Chain{Calls: FastRetries + 1, Budget: MaxRetries, Next: true}); d.Verdict != Retry || d.Quiet {
		t.Fatalf("infra failure with refusal class -> %+v, want visible Retry", d)
	}
	// Single-channel refusal caps at FastRetries then stops with StopAllChannels.
	n, d := spend(t, Failure{Class: FailAuth}, Chain{Budget: MaxRetries, Next: false})
	if n != FastRetries+1 || d.Verdict != Stop || d.Stop != StopAllChannels {
		t.Fatalf("single channel 401: calls=%d d=%+v, want %d StopAllChannels", n, d, FastRetries+1)
	}
}

// This deployment's storage failing before the send (the usage row or the
// balance cannot be read) is retried like a failed request but is not the
// channel's failure: once the retries are spent the call ends there, the
// channel neither given up nor blamed. A switch the user asked for still
// moves on.
func TestDecideInfraFailure(t *testing.T) {
	f := Failure{Class: FailUnavailable, Infra: true}
	n, d := spend(t, f, Chain{Budget: MaxRetries, Next: true})
	if n != MaxRetries+1 || d.Verdict != End || d.Blame {
		t.Fatalf("after %d calls %+v, want End unblamed after %d", n, d, MaxRetries+1)
	}
	f.Skipped = true
	if d := Decide(f, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || d.Reason != ReasonSkipped {
		t.Fatalf("skipped %+v", d)
	}
}

// Old TestSeriesStopKind and TestSeriesSwitchedByHand: a channel given up
// moves the run on by itself, or, switching by hand, only when the user
// asked; otherwise the run stops, its channel failed while another is left,
// every channel failed when none is.
func TestDecideStop(t *testing.T) {
	fail := Failure{Class: FailUnavailable}
	for _, c := range []struct {
		name  string
		f     Failure
		ch    Chain
		calls int
		want  Verdict
		stop  StopKind
	}{
		{"auto with a channel left", fail, Chain{Budget: MaxRetries, Next: true}, 11, Switch, ""},
		{"auto last channel", fail, Chain{Budget: MaxRetries}, 11, Stop, StopAllChannels},
		{"manual retries spent", fail, Chain{Budget: MaxRetries, Manual: true, Next: true}, 11, Stop, StopChannelFailed},
		{"manual undecryptable key", Failure{Class: FailUnavailable, Setup: ReasonDecryptFailed},
			Chain{Budget: MaxRetries, Manual: true, Next: true}, 1, Stop, StopChannelFailed},
		{"manual with nothing left", fail, Chain{Budget: MaxRetries, Manual: true}, 11, Stop, StopAllChannels},
		{"manual, the user switched", Failure{Class: FailUnavailable, Skipped: true},
			Chain{Budget: MaxRetries, Manual: true, Next: true}, 1, Switch, ""},
		{"a skip with nothing left", Failure{Class: FailUnavailable, Skipped: true},
			Chain{Budget: MaxRetries, Next: false}, 1, Stop, StopAllChannels},
	} {
		t.Run(c.name, func(t *testing.T) {
			n, d := spend(t, c.f, c.ch)
			if n != c.calls || d.Verdict != c.want || d.Stop != c.stop {
				t.Fatalf("after %d calls: %+v, want %d calls, %v %q", n, d, c.calls, c.want, c.stop)
			}
		})
	}
}

// A manual skip spends the channel without inventing a failure.
func TestDecideSkip(t *testing.T) {
	d := Decide(Failure{Class: FailUnavailable, Skipped: true}, Chain{Calls: 1, Budget: MaxRetries, Next: true})
	if d.Verdict != Switch || d.Blame || d.Reason != ReasonSkipped {
		t.Fatalf("skip: %+v", d)
	}
}

// A failed path, the user's computer, is not the channel's: like any
// failure it is retried, since the computer may come back; once the
// retries are spent every channel sent from it goes with it, the reason
// the path's, and none is blamed. With nothing sent from elsewhere the run
// stops.
func TestDecidePathFailure(t *testing.T) {
	for _, why := range []FallbackReason{ReasonMachineUnavailable, ReasonRetriesExhausted} {
		f := Failure{Class: FailUnavailable, Path: why}
		n, d := spend(t, f, Chain{Budget: MaxRetries, Next: true})
		if n != MaxRetries+1 || d.Verdict != Switch || d.Reason != why || d.Blame || !d.Path {
			t.Fatalf("%s: after %d calls %+v", why, n, d)
		}
		if d := Decide(f, Chain{Calls: MaxRetries + 1, Budget: MaxRetries}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame {
			t.Fatalf("%s, nothing else: %+v", why, d)
		}
	}
	skip := Failure{Class: FailInterrupted, Path: ReasonMachineUnavailable, Skipped: true}
	if d := Decide(skip, Chain{Calls: 1, Budget: MaxRetries, Next: true}); !d.Path || d.Blame || d.Reason != ReasonSkipped {
		t.Fatalf("skip during path failure keeps path sibling skip with ReasonSkipped: %+v", d)
	}
	explicitSkip := Failure{Class: FailInterrupted, Skipped: true}
	if d := Decide(explicitSkip, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Path || d.Blame || d.Reason != ReasonSkipped {
		t.Fatalf("skip without path: %+v", d)
	}
}

func TestSentFrom(t *testing.T) {
	m1 := Location{Kind: egressdomain.LocationMachine, Machine: "m1"}
	cs := []Candidate{{Channel: "a", Location: m1}, {Channel: "b", Location: Location{Kind: egressdomain.LocationServer}},
		{Channel: "c", Upstream: "x", Location: m1}, {Channel: "d", Location: Location{Kind: egressdomain.LocationMachine, Machine: "m2"}}}
	got := SentFrom(cs, m1)
	if len(got) != 2 || !got[cs[0].HealthKey()] || !got[cs[2].HealthKey()] {
		t.Fatalf("sent from m1: %v", got)
	}
}

// Slow-TTFT automatic switches leave the channel at once without retrying or
// blaming it; a path failure or user skip still takes precedence.
func TestDecideSlowTTFT(t *testing.T) {
	slow := Failure{Class: FailUnavailable, SlowTTFT: true}
	if d := Decide(slow, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || d.Path || d.Reason != ReasonSlowTTFT {
		t.Fatalf("auto next: %+v", d)
	}
	if d := Decide(slow, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame || d.Reason != ReasonSlowTTFT {
		t.Fatalf("no next: %+v", d)
	}
	if d := Decide(slow, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Stop || d.Stop != StopChannelFailed || d.Blame || d.Reason != ReasonSlowTTFT {
		t.Fatalf("manual: %+v", d)
	}
	pathSlow := Failure{Class: FailUnavailable, SlowTTFT: true, Path: ReasonMachineUnavailable}
	if d := Decide(pathSlow, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || !d.Path || d.Reason != ReasonMachineUnavailable {
		t.Fatalf("path wins over slow_ttft: %+v", d)
	}
	skipSlow := Failure{Class: FailInterrupted, SlowTTFT: true, Skipped: true}
	if d := Decide(skipSlow, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Switch || d.Blame || d.Path || d.Reason != ReasonSkipped {
		t.Fatalf("skip wins over slow_ttft: %+v", d)
	}
}

// First-frame timeout redline skips retries and blames the channel unless a
// path failure (such as a computer still in reconnect grace) explains the expiry.
func TestDecideFirstFrameTimeout(t *testing.T) {
	hard := Failure{Class: FailUnavailable, HardTimeout: true}
	if d := Decide(hard, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || !d.Blame || d.Path || d.Reason != ReasonFirstFrameTimeout {
		t.Fatalf("auto next: %+v", d)
	}
	if d := Decide(hard, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Stop || d.Stop != StopChannelFailed || !d.Blame || d.Reason != ReasonFirstFrameTimeout {
		t.Fatalf("manual: %+v", d)
	}
	if d := Decide(hard, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || !d.Blame || d.Reason != ReasonFirstFrameTimeout {
		t.Fatalf("no next: %+v", d)
	}
	pathHard := Failure{Class: FailUnavailable, HardTimeout: true, Path: ReasonMachineUnavailable}
	if d := Decide(pathHard, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || !d.Path || d.Reason != ReasonMachineUnavailable {
		t.Fatalf("path wins over hard_timeout: %+v", d)
	}
	if d := Decide(pathHard, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame || !d.Path || d.Reason != ReasonMachineUnavailable {
		t.Fatalf("path hard_timeout no next: %+v", d)
	}
	skipHard := Failure{Class: FailInterrupted, HardTimeout: true, Skipped: true}
	if d := Decide(skipHard, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Switch || !d.Blame || d.Path || d.Reason != ReasonSkipped {
		t.Fatalf("skip wins over hard_timeout: %+v", d)
	}
}

// Mid-flight machine disconnect during a hard first-frame timeout enters
// reconnect retry in automatic mode (with or without a backup channel), stops
// unblamed in manual mode, skips further local backoff retries once reconnect
// grace expires, and never retries non-idempotent sent calls or caller-lease
// loss.
func TestDecideHardTimeoutExecutorAndCallerLost(t *testing.T) {
	lost := Failure{Class: FailUnavailable, HardTimeout: true, Path: ReasonRetriesExhausted, ExecutorLost: true}
	if d := Decide(lost, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Retry || d.Blame {
		t.Fatalf("executor lost with backup: %+v, want unblamed Retry", d)
	}
	if d := Decide(lost, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Retry || d.Blame {
		t.Fatalf("executor lost without backup: %+v, want unblamed Retry", d)
	}
	if d := Decide(lost, Chain{Calls: MaxRetries + 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || !d.Path || d.Reason != ReasonRetriesExhausted {
		t.Fatalf("executor lost budget spent with backup: %+v, want unblamed Path Switch", d)
	}
	if d := Decide(lost, Chain{Calls: MaxRetries + 1, Budget: MaxRetries, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame || !d.Path || d.Reason != ReasonRetriesExhausted {
		t.Fatalf("executor lost budget spent: %+v, want StopAllChannels", d)
	}
	if d := Decide(lost, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Stop || d.Stop != StopChannelFailed || d.Blame || !d.Path {
		t.Fatalf("executor lost manual with backup: %+v, want StopChannelFailed unblamed", d)
	}
	if d := Decide(lost, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame || !d.Path {
		t.Fatalf("executor lost manual without backup: %+v, want StopAllChannels unblamed", d)
	}

	graceExpired := Failure{Class: FailUnavailable, Path: ReasonMachineUnavailable, GraceExpired: true}
	if d := Decide(graceExpired, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || !d.Path || d.Reason != ReasonMachineUnavailable {
		t.Fatalf("grace expired with backup: %+v, want immediate unblamed Path Switch", d)
	}
	if d := Decide(graceExpired, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame || !d.Path || d.Reason != ReasonMachineUnavailable {
		t.Fatalf("grace expired without backup: %+v, want immediate unblamed StopAllChannels", d)
	}
	if d := Decide(graceExpired, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Stop || d.Stop != StopChannelFailed || d.Blame || !d.Path || d.Reason != ReasonMachineUnavailable {
		t.Fatalf("grace expired manual: %+v, want immediate unblamed StopChannelFailed", d)
	}

	inGrace := Failure{Class: FailUnavailable, HardTimeout: true, Path: ReasonMachineUnavailable, InGrace: true}
	if d := Decide(inGrace, Chain{Calls: 2, Budget: MaxRetries, Next: true}); d.Verdict != Retry || d.Blame {
		t.Fatalf("in-grace hard timeout with backup: %+v, want unblamed Retry", d)
	}
	if d := Decide(inGrace, Chain{Calls: 2, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Stop || d.Stop != StopChannelFailed || d.Blame || !d.Path {
		t.Fatalf("in-grace hard timeout manual: %+v, want StopChannelFailed", d)
	}
	// RouteCursor lifts FastRetries cap to MaxRetries on mid-flight disconnect or in-grace timeout.
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	cur := RouteCursor{
		Candidates: []Candidate{
			{Channel: "a", Upstream: "u1"},
			{Channel: "b", Upstream: "u2"},
		},
		Failures: HealthMap{},
		Spent:    map[string]bool{},
		Policy:   DefaultRetryPolicy(),
	}
	cur.Enter(now, true) // cold with healthy backup -> Budget = FastRetries (2)
	for range FastRetries {
		if d := cur.Judge(Failure{Class: FailUnavailable}, 1, now); d.Verdict != Retry {
			t.Fatalf("prior 503 retry: %+v", d)
		}
	}
	if d := cur.Judge(lost, 1, now); d.Verdict != Retry || d.Blame || d.Quiet {
		t.Fatalf("cold channel after FastRetries prior 503s hitting executor lost: %+v, want non-quiet Retry", d)
	}
	if d := cur.Judge(inGrace, 1, now); d.Verdict != Retry || d.Blame || d.Quiet {
		t.Fatalf("cold channel continuing in-grace reconnect: %+v, want non-quiet Retry", d)
	}

	nonIdem := lost
	nonIdem.NonIdempotent = true
	nonIdem.Sent = true
	if d := Decide(nonIdem, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != End || d.Blame {
		t.Fatalf("non-idempotent sent executor lost: %+v, want End", d)
	}
	if d := Decide(nonIdem, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != End || d.Blame {
		t.Fatalf("non-idempotent sent executor lost with backup: %+v, want End", d)
	}

	for _, f := range []Failure{
		{Class: FailInterrupted, CallerLost: true},
		{Class: FailUnavailable, HardTimeout: true, CallerLost: true},
		{Class: FailInterrupted, CallerLost: true, Skipped: true},
	} {
		if f.ChannelFault() {
			t.Fatalf("CallerLost ChannelFault = true for %+v", f)
		}
		for _, ch := range []Chain{
			{Calls: 1, Budget: MaxRetries, Next: true},
			{Calls: 1, Budget: MaxRetries, Next: false},
			{Calls: 1, Budget: MaxRetries, Manual: true, Next: true},
		} {
			if d := Decide(f, ch); d.Verdict != End || d.Blame {
				t.Fatalf("CallerLost (%+v, %+v) = %+v, want End unblamed", f, ch, d)
			}
		}
	}
}

// Send-protection timeouts switch or stop without retrying, blaming, or
// skipping sibling channels (unless a machine Path failure also explains it),
// and still end non-idempotent sent requests to prevent double billing.
func TestDecideSendTimeout(t *testing.T) {
	st := Failure{Class: FailUnavailable, SendTimeout: true}
	if st.ChannelFault() {
		t.Fatal("SendTimeout ChannelFault = true, want false")
	}
	if d := Decide(st, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || d.Path || d.Reason != ReasonSendTimeout {
		t.Fatalf("auto next: %+v, want unblamed non-path Switch ReasonSendTimeout", d)
	}
	if d := Decide(st, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame || d.Path || d.Reason != ReasonSendTimeout {
		t.Fatalf("no next: %+v, want unblamed StopAllChannels ReasonSendTimeout", d)
	}
	if d := Decide(st, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Stop || d.Stop != StopChannelFailed || d.Blame || d.Path || d.Reason != ReasonSendTimeout {
		t.Fatalf("manual: %+v, want unblamed StopChannelFailed ReasonSendTimeout", d)
	}

	nonIdemSent := Failure{Class: FailUnavailable, SendTimeout: true, NonIdempotent: true, Sent: true}
	if d := Decide(nonIdemSent, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != End || d.Blame {
		t.Fatalf("non-idempotent sent send_timeout: %+v, want End", d)
	}
	nonIdemUnsent := Failure{Class: FailUnavailable, SendTimeout: true, NonIdempotent: true, Sent: false}
	if d := Decide(nonIdemUnsent, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || d.Reason != ReasonSendTimeout {
		t.Fatalf("non-idempotent unsent send_timeout: %+v, want Switch ReasonSendTimeout", d)
	}

	pathOffline := Failure{Class: FailUnavailable, SendTimeout: true, Path: ReasonMachineUnavailable}
	if d := Decide(pathOffline, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || !d.Path || d.Reason != ReasonMachineUnavailable {
		t.Fatalf("path offline send_timeout: %+v, want path Switch", d)
	}
	if d := Decide(pathOffline, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Stop || d.Stop != StopAllChannels || d.Blame || !d.Path {
		t.Fatalf("path offline send_timeout no next: %+v, want StopAllChannels", d)
	}

	pathLost := Failure{Class: FailUnavailable, SendTimeout: true, Path: ReasonRetriesExhausted, ExecutorLost: true}
	if d := Decide(pathLost, Chain{Calls: 1, Budget: MaxRetries, Next: true}); d.Verdict != Retry || d.Blame {
		t.Fatalf("executor lost send_timeout with backup: %+v, want unblamed Retry", d)
	}
	if d := Decide(pathLost, Chain{Calls: 1, Budget: MaxRetries, Next: false}); d.Verdict != Retry || d.Blame {
		t.Fatalf("executor lost send_timeout without backup: %+v, want unblamed Retry", d)
	}
	if d := Decide(pathLost, Chain{Calls: MaxRetries + 1, Budget: MaxRetries, Next: true}); d.Verdict != Switch || d.Blame || !d.Path || d.Reason != ReasonRetriesExhausted {
		t.Fatalf("executor lost send_timeout budget spent with backup: %+v, want path Switch", d)
	}
	if d := Decide(pathLost, Chain{Calls: 1, Budget: MaxRetries, Manual: true, Next: true}); d.Verdict != Stop || d.Stop != StopChannelFailed || d.Blame || !d.Path {
		t.Fatalf("executor lost send_timeout manual: %+v, want StopChannelFailed", d)
	}
}

func TestRouteCursorBlameScope(t *testing.T) {
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	alice := OwnerScope("alice")
	newCur := func(scope Scope) *RouteCursor {
		cur := &RouteCursor{
			Owner: "alice",
			Candidates: []Candidate{
				{Channel: "ch1", Scope: scope, Upstream: "m1"},
				{Channel: "ch2", Scope: alice, Upstream: "m1"},
			},
			Failures: HealthMap{},
			Spent:    map[string]bool{},
			Policy:   RetryPolicy{MaxRetries: 5, SuspectWindow: 30 * time.Minute},
		}
		cur.Enter(now, false)
		return cur
	}

	t.Run("system refusals and credits do not blame while mixed 503 then 400 blames SystemScope", func(t *testing.T) {
		for _, f := range []Failure{
			{Class: FailBadRequest},
			{Class: FailContentFiltered},
			{Class: FailUnavailable, Setup: ReasonCreditsExhausted},
		} {
			cur := newCur(SystemScope())
			var d Decision
			for range FastRetries + 1 {
				d = cur.Judge(f, 1, now)
				if d.Verdict != Retry {
					break
				}
			}
			if d.Verdict != Switch || d.Blame || d.BlameScope.Valid() || len(cur.Failures) != 0 {
				t.Fatalf("system %+v -> d=%+v failures=%v, want unblamed Switch", f, d, cur.Failures)
			}
		}

		cur := newCur(SystemScope())
		for range FastRetries {
			if d := cur.Judge(Failure{Class: FailUnavailable}, 1, now); d.Verdict != Retry {
				t.Fatalf("503 retry: %+v", d)
			}
		}
		d := cur.Judge(Failure{Class: FailBadRequest}, 1, now)
		if d.Verdict != Switch || !d.Blame || !d.BlameScope.IsSystem() || cur.Failures[HealthEntry{Scope: SystemScope(), Key: "ch1|m1"}].IsZero() {
			t.Fatalf("503,503,400 on system -> d=%+v failures=%v, want SystemScope blame", d, cur.Failures)
		}
	})

	t.Run("system HardTimeout always blames OwnerScope even after merged inner fault", func(t *testing.T) {
		for _, skipped := range []bool{false, true} {
			inner := newCur(SystemScope())
			inner.RecordFault(SystemScope())
			outer := newCur(SystemScope())
			outer.MergeFault(inner)
			d := outer.Judge(Failure{Class: FailUnavailable, HardTimeout: true, Skipped: skipped}, 1, now)
			if d.Verdict != Switch || !d.Blame || d.BlameScope != alice {
				t.Fatalf("system HardTimeout skipped=%t -> %+v, want BlameScope=%v", skipped, d, alice)
			}
		}
	})

	t.Run("AggregatePass blames only when inner source fault was merged", func(t *testing.T) {
		clean := newCur(SystemScope())
		clean.Policy.MaxRetries = 0
		clean.Enter(now, false)
		d := clean.Judge(Failure{Class: FailUnavailable, AggregatePass: true}, 1, now)
		if d.Verdict != Switch || d.Blame || d.BlameScope.Valid() {
			t.Fatalf("clean AggregatePass -> %+v, want unblamed Switch", d)
		}

		faulted := newCur(SystemScope())
		faulted.Policy.MaxRetries = 0
		faulted.Enter(now, false)
		faulted.RecordFault(SystemScope())
		d = faulted.Judge(Failure{Class: FailUnavailable, AggregatePass: true}, 1, now)
		if d.Verdict != Switch || !d.Blame || !d.BlameScope.IsSystem() {
			t.Fatalf("faulted AggregatePass -> %+v, want SystemScope blame", d)
		}

		sendStall := newCur(SystemScope())
		sendStall.Policy.MaxRetries = 0
		sendStall.Enter(now, false)
		sendStall.RecordFault(SystemScope())
		d = sendStall.Judge(Failure{Class: FailUnavailable, AggregatePass: true, SendTimeout: true}, 1, now)
		if d.Verdict != Switch || d.Blame || d.BlameScope.Valid() || d.Reason != ReasonSendTimeout {
			t.Fatalf("faulted AggregatePass with SendTimeout -> %+v, want unblamed ReasonSendTimeout Switch", d)
		}
	})

	t.Run("expired failure mark does not probe yet clears on serve", func(t *testing.T) {
		cur := newCur(SystemScope())
		expiredAt := now.Add(-cur.Policy.SuspectWindow - time.Minute)
		cur.Failures.Set(SystemScope(), "ch1|m1", expiredAt)
		cur.Enter(now, false)
		if cur.Probing {
			t.Fatal("expired failure mark should not enable Probing")
		}
		marks, _ := cur.Served()
		if len(marks) != 1 || marks[0].Scope != SystemScope() || !marks[0].At.Equal(expiredAt) {
			t.Fatalf("Served marks = %+v, want [{System %v}]", marks, expiredAt)
		}
		if len(cur.Failures) != 0 {
			t.Fatalf("expired failure left in cursor map after Served: %v", cur.Failures)
		}
	})

	t.Run("owner channel blames OwnerScope on all ChannelFaults", func(t *testing.T) {
		cur := newCur(alice)
		var d Decision
		for range FastRetries + 1 {
			d = cur.Judge(Failure{Class: FailBadRequest}, 1, now)
			if d.Verdict != Retry {
				break
			}
		}
		if d.Verdict != Switch || !d.Blame || d.BlameScope != alice {
			t.Fatalf("owner 400 -> %+v, want OwnerScope blame", d)
		}
	})
}
