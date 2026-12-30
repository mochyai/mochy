package app

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/runevent"
)

// The retries of one channel, the move to the next and the user's
// switch-now, ported from the old internal/biz/model_retry_test.go,
// model_retry_internal_test.go and internal/service/start_run_test.go.

const overloaded = "503 upstream overloaded"

// run binds e.spec with log and runs one turn, streamed or generated, and
// returns its reply and error.
func (e *bindEnv) run(t *testing.T, log *noticeLog, stream bool) (string, error) {
	t.Helper()
	if log != nil {
		e.spec.Notices = log
	}
	b, err := e.router.Bind(context.Background(), e.spec)
	if err != nil {
		return "", err
	}
	defer b.Release()
	n := 0
	return agentRun(t, b, stream, &n)
}

func ref(id string) domain.ChannelRef {
	return domain.ChannelRef{ID: domain.ChannelID(id), Upstream: "up-" + id, Key: id, Name: id}
}

func statusOf(err error) int {
	var ce *CallError
	if errors.As(err, &ce) {
		return ce.Status
	}
	return 0
}

// A failed call on a warm channel is retried on its channel, each retry
// announced with its attempt; a call that then succeeds never leaves the channel.
func TestModelCallRetriedOnItsChannel(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.warm("a")
	e.sender.script["a"] = failing(3, 503, overloaded)
	var log noticeLog
	reply, err := e.run(t, &log, true)
	retries, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || e.sender.count("a") != 4 || e.sender.count("b") != 0 || len(fallbacks) != 0 {
		t.Fatalf("err=%v reply=%q calls=%d/%d fallbacks=%+v", err, reply, e.sender.count("a"), e.sender.count("b"), fallbacks)
	}
	if len(retries) != 3 {
		t.Fatalf("retries = %+v", retries)
	}
	for i, r := range retries {
		if r.Reason != RetryRequestFailed || r.Attempt != i+1 || r.MaxRetries != domain.MaxRetries || !r.Switchable ||
			r.Channel != ref("a") || statusOf(r.Err) != 503 {
			t.Fatalf("retry %d = %+v", i, r)
		}
	}
	if got := e.states.savedLog(); !slices.Equal(got, []string{"a/0"}) {
		t.Fatalf("saved %v", got)
	}
}

// With no channel to switch to, a retry is announced without a switch.
func TestRetryOnTheOnlyChannelIsNotSwitchable(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.sender.script["a"] = failing(1, 503, overloaded)
	var log noticeLog
	if _, err := e.run(t, &log, true); err != nil {
		t.Fatal(err)
	}
	if retries, _ := log.snapshot(); len(retries) != 1 || retries[0].Switchable {
		t.Fatalf("retries %+v", retries)
	}
}

// Once a cold primary channel's fast retries are spent the call switches to
// the next channel silently, records it with the spent one left out until a
// call is served, and the reply is the serving channel's.
func TestModelCallSwitchesChannelAfterRetries(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.sender.script["a"] = failing(11, 503, overloaded)
	var log noticeLog
	reply, err := e.run(t, &log, true)
	retries, fallbacks := log.snapshot()
	wantA := domain.FastRetries + 1
	if err != nil || reply != "ok" || e.sender.count("a") != wantA || e.sender.count("b") != 1 || len(retries) != 0 {
		t.Fatalf("err=%v reply=%q calls=%d/%d retries=%d", err, reply, e.sender.count("a"), e.sender.count("b"), len(retries))
	}
	if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") || fallbacks[0].Attempt != 1 ||
		fallbacks[0].Reason != domain.ReasonRetriesExhausted || statusOf(fallbacks[0].Err) != 503 {
		t.Fatalf("fallbacks = %+v", fallbacks)
	}
	// Old TestChatResolvedProviderFallback_FailedCandidateKeepsAttribution:
	// every failed request is a usage row of its own channel.
	want := slices.Repeat([]string{"begin:a", "finish:a:failed"}, wantA)
	if got := e.usage.events; !slices.Equal(got, append(want, "begin:b", "finish:b:ok")) {
		t.Fatalf("usage %v", got)
	}
	if got := e.states.savedLog(); !slices.Equal(got, []string{"b/1", "b/0"}) {
		t.Fatalf("saved %v", got)
	}
	if got := e.states.markLog(); !slices.Equal(got, []string{"failed a|up-a"}) {
		t.Fatalf("health %v", got)
	}
	if last := e.chats.configs[len(e.chats.configs)-1]; last.Upstream != "up-b" {
		t.Fatalf("served by %s", last.Upstream)
	}
}

// With switching by hand the call ends on its channel with the upstream's
// own error once retries are spent, and the run stops with its channel
// failed: continuing stays on it.
func TestManualSwitchStaysOnChannel(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.manual()
	e.sender.script["a"] = failing(11, 503, overloaded)
	var log noticeLog
	_, err := e.run(t, &log, true)
	var ce *CallError
	if !errors.As(err, &ce) || ce.Status != 503 || strings.Contains(err.Error(), "exceeds max retries") ||
		ce.Stop == nil || ce.Stop.Kind != domain.StopChannelFailed || ce.Stop.Channel != ref("a") || ce.Stop.At.IsZero() {
		t.Fatalf("err = %v stop %+v", err, ce)
	}
	_, fallbacks := log.snapshot()
	if e.sender.count("a") != 11 || e.sender.count("b") != 0 || len(fallbacks) != 0 {
		t.Fatalf("calls=%d/%d fallbacks=%+v", e.sender.count("a"), e.sender.count("b"), fallbacks)
	}
	if got := e.states.savedLog(); !slices.Equal(got, []string{"a/0"}) {
		t.Fatalf("saved %v", got)
	}
}

// What cannot change by retrying moves on at once; on a warm channel,
// transient failures get full retries while upstream refusals are capped at
// FastRetries silent attempts (old TestSeriesErrorClasses).
func TestCallErrorClasses(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		setup       func(e *bindEnv)
		sent        int // requests a gets
		wantRetries int
		reason      domain.FallbackReason
	}{
		{"relayed no balance", func(e *bindEnv) { e.sender.script["a"] = failing(11, 402, "insufficient balance") }, 3, 0, domain.ReasonRetriesExhausted},
		{"relayed banned", func(e *bindEnv) { e.sender.script["a"] = failing(11, 403, "account banned") }, 3, 0, domain.ReasonRetriesExhausted},
		{"bad key", func(e *bindEnv) { e.sender.script["a"] = failing(11, 401, "invalid_api_key") }, 3, 0, domain.ReasonRetriesExhausted},
		{"plain 400", func(e *bindEnv) { e.sender.script["a"] = failing(11, 400, "tools[0].name is invalid") }, 3, 0, domain.ReasonRetriesExhausted},
		{"monthly spending cap exceeded", func(e *bindEnv) {
			e.sender.script["a"] = failing(11, 429, `{"error":{"message":"Your project has exceeded its monthly spending cap.","status":"RESOURCE_EXHAUSTED"}}`)
		}, 3, 0, domain.ReasonRetriesExhausted},
		{"rate limited", func(e *bindEnv) { e.sender.script["a"] = failing(11, 429, "") }, 11, 10, domain.ReasonRetriesExhausted},
		{"undecryptable key", func(e *bindEnv) { e.creds.fail["a"] = ErrCredentialUndecryptable }, 0, 0, domain.ReasonDecryptFailed},
		{"client not built", func(e *bindEnv) {
			e.chats.newFail = map[domain.ChannelID]error{"a": errors.New("bad config")}
		}, 0, 0, domain.ReasonModelCreateFailed},
		// The deployment refuses the channel's address on every dial, so a
		// retry is the same refusal: one request, then the next channel.
		{"address on a private network", func(e *bindEnv) {
			e.sender.script["a"] = []reply{{sendErr: &egress.Error{Kind: egress.KindBlocked, Reason: egress.ReasonPrivateNetwork,
				Err: errors.New("egress: private network blocked: 10.0.0.5")}}}
		}, 1, 0, domain.ReasonPrivateNetwork},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.warm("a")
			c.setup(e)
			var log noticeLog
			reply, err := e.run(t, &log, true)
			retries, fallbacks := log.snapshot()
			if err != nil || reply != "ok" || e.sender.count("a") != c.sent || e.sender.count("b") != 1 || len(retries) != c.wantRetries {
				t.Fatalf("err=%v reply=%q sent=%d/%d retries=%d (want %d)", err, reply, e.sender.count("a"), e.sender.count("b"), len(retries), c.wantRetries)
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != c.reason {
				t.Fatalf("fallbacks %+v", fallbacks)
			}
		})
	}
}

// Old compactsOverflow: a request too long for the window is the run's to
// compact, not a failure of its channel. The call ends at once with it,
// whether the upstream refused the request or broke its 200 stream with
// the rejection: no retry, no switch, no suspect mark, the rejected
// request in usage as failed.
func TestContextOverflowEndsTheCall(t *testing.T) {
	t.Parallel()
	const rejection = `{"type":"invalid_request_error","code":"context_length_exceeded","message":"Your input exceeds the context window of this model."}`
	for _, c := range []struct {
		name  string
		reply reply
	}{
		{"refused", reply{status: 400, body: []string{rejection}}},
		{"stream broke", reply{status: 200, tailErr: errors.New("failed to read stream: received error while streaming: " + rejection)}},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.sender.script["a"] = []reply{c.reply}
			var log noticeLog
			_, err := e.run(t, &log, true)
			var ce *CallError
			if !errors.As(err, &ce) || ce.Class != domain.FailContextOverflow || ce.Stop != nil {
				t.Fatalf("err = %v", err)
			}
			retries, fallbacks := log.snapshot()
			if e.sender.count("a") != 1 || e.sender.count("b") != 0 || len(retries) != 0 || len(fallbacks) != 0 {
				t.Fatalf("sent %d/%d, retries %+v, fallbacks %+v", e.sender.count("a"), e.sender.count("b"), retries, fallbacks)
			}
			if marks := e.states.markLog(); len(marks) != 0 || len(e.states.failing()) != 0 {
				t.Fatalf("marks %v", marks)
			}
			if !e.usage.paired() || !slices.Equal(e.usage.events, []string{"begin:a", "finish:a:failed"}) {
				t.Fatalf("usage %v", e.usage.events)
			}
		})
	}
}

// memory-2#45: glm on packyapi fails a request with tools at random with
// 400 "tools[0].name is invalid"; the retry goes through.
func TestRandomBadRequestIsRetried(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.sender.script["a"] = failing(1, 400, `{"error":{"message":"tools[0].function.name is invalid"}}`)
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" || e.sender.count("a") != 2 {
		t.Fatalf("err=%v reply=%q sent=%d", err, reply, e.sender.count("a"))
	}
}

// A stream that fails midway is called again; after its channel's retries
// it hands the round to the next channel (the half rounds are withdrawn by
// the loop).
func TestMidStreamFailureIsRetried(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.sender.script["a"] = midStream(1)
	if reply, err := e.run(t, nil, true); err != nil || reply != "ok" || e.sender.count("a") != 2 {
		t.Fatalf("err=%v reply=%q sent=%d", err, reply, e.sender.count("a"))
	}
	e = newBindEnv(t, "a", "b")
	e.sender.script["a"] = midStream(11)
	var log noticeLog
	reply, err := e.run(t, &log, true)
	_, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || e.sender.count("a") != domain.FastRetries+1 || e.sender.count("b") != 1 || len(fallbacks) != 1 {
		t.Fatalf("err=%v reply=%q sent=%d/%d fallbacks=%d", err, reply, e.sender.count("a"), e.sender.count("b"), len(fallbacks))
	}
}

// failoverPaths runs a call through each failover path: a chat
// run streams, an internal one generates.
var failoverPaths = []struct {
	name   string
	stream bool
}{{"stream", true}, {"generate", false}}

// A switch the user asks for while a call hangs ends that call, moves
// the call on at once, and leaves an existing failure unchanged.
func TestSwitchEndsAHungCall(t *testing.T) {
	t.Parallel()
	for _, path := range failoverPaths {
		t.Run(path.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			prior := time.Now().Add(-time.Minute)
			e.states.seedFailure(domain.OwnerScope(owner), hk("a"), prior)
			e.sender.hung = make(chan string, 1)
			e.sender.script["a"] = []reply{{hang: true}}
			go func() {
				<-e.sender.hung
				if err := e.router.SwitchNow(context.Background(), owner, "b1", "m1", "", ""); err != nil {
					t.Error(err)
				}
			}()
			var log noticeLog
			reply, err := e.run(t, &log, path.stream)
			_, fallbacks := log.snapshot()
			if err != nil || reply != "ok" || e.sender.count("b") != 1 {
				t.Fatalf("err=%v reply=%q calls b=%d", err, reply, e.sender.count("b"))
			}
			if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonSkipped || fallbacks[0].Err != nil {
				t.Fatalf("fallbacks %+v", fallbacks)
			}
			if got := e.states.markLog(); len(got) != 0 || !e.states.failing()[hk("a")].Equal(prior) {
				t.Fatalf("unexpected writes %v, health = %v", got, e.states.failing())
			}
		})
	}
}

// A channel the user chooses is reached even when the call already spent
// it: back on it, it gets its retries in full and serves.
func TestUserChosenSpentChannelIsReached(t *testing.T) {
	t.Parallel()
	for _, path := range failoverPaths {
		t.Run(path.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.sender.hung = make(chan string, 1)
			e.sender.script["a"] = failing(domain.FastRetries+1, 503, overloaded)
			e.sender.script["b"] = []reply{{hang: true}}
			go func() {
				<-e.sender.hung
				_ = e.router.SwitchNow(context.Background(), owner, "b1", "m1", "b", "a")
			}()
			reply, err := e.run(t, nil, path.stream)
			if err != nil || reply != "ok" || e.sender.count("a") != domain.FastRetries+2 || e.sender.count("b") != 1 {
				t.Fatalf("err=%v reply=%q calls=%d/%d", err, reply, e.sender.count("a"), e.sender.count("b"))
			}
		})
	}
}

// Back on a spent channel by the user's choice, a call whose retries are
// spent again still goes on to the channel it never tried.
func TestChainGoesOnPastAChosenSpentChannel(t *testing.T) {
	t.Parallel()
	for _, path := range failoverPaths {
		t.Run(path.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b", "c")
			e.sender.hung = make(chan string, 1)
			// 3 cold attempts on a + 11 full attempts when user explicitly switches back to a.
			e.sender.script["a"] = failing(domain.FastRetries+1+domain.MaxRetries+1, 503, overloaded)
			e.sender.script["b"] = []reply{{hang: true}}
			go func() {
				<-e.sender.hung
				_ = e.router.SwitchNow(context.Background(), owner, "b1", "m1", "b", "a")
			}()
			reply, err := e.run(t, nil, path.stream)
			wantA := domain.FastRetries + 1 + domain.MaxRetries + 1
			if err != nil || reply != "ok" || e.sender.count("a") != wantA || e.sender.count("b") != 1 || e.sender.count("c") != 1 {
				t.Fatalf("err=%v reply=%q calls=%d/%d/%d", err, reply, e.sender.count("a"), e.sender.count("b"), e.sender.count("c"))
			}
		})
	}
}

// A chain whose every channel fails ends with the last channel's own
// error, as a run with no channel left, and records every one spent.
func TestFailingChainSurfacesItsLastError(t *testing.T) {
	t.Parallel()
	for _, path := range failoverPaths {
		t.Run(path.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			e.sender.script["a"] = failing(11, 503, overloaded)
			e.sender.script["b"] = failing(11, 502, "502 Bad Gateway: last channel")
			_, err := e.run(t, nil, path.stream)
			var ce *CallError
			if !errors.As(err, &ce) || ce.Status != 502 || !strings.Contains(err.Error(), "last channel") ||
				strings.Contains(err.Error(), "exceeds max retries") || ce.Stop == nil ||
				ce.Stop.Kind != domain.StopAllChannels || ce.Stop.Channel != ref("b") {
				t.Fatalf("err=%v stop=%+v", err, ce)
			}
			if e.sender.count("a") != domain.FastRetries+1 || e.sender.count("b") != 11 {
				t.Fatalf("calls=%d/%d", e.sender.count("a"), e.sender.count("b"))
			}
			if got := e.states.savedLog(); !slices.Equal(got, []string{"b/1", "b/2"}) {
				t.Fatalf("saved %v", got)
			}
		})
	}
}

// A second click from the channel the first one left is dropped: the
// channel the call moved to goes on serving, and the user, now seeing it,
// switches back.
func TestRepeatedSwitchDoesNotCancelTheNewChannel(t *testing.T) {
	t.Parallel()
	for _, path := range failoverPaths {
		t.Run(path.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				e := newBindEnv(t, "a", "b")
				e.sender.hung = make(chan string, 2)
				e.sender.script["a"] = []reply{{hang: true}}
				e.sender.script["b"] = []reply{{hang: true}}
				go func() {
					<-e.sender.hung
					_ = e.router.SwitchNow(context.Background(), owner, "b1", "m1", "a", "b")
					<-e.sender.hung
					_ = e.router.SwitchNow(context.Background(), owner, "b1", "m1", "a", "b")
					synctest.Wait()
					_ = e.router.SwitchNow(context.Background(), owner, "b1", "m1", "b", "a")
				}()
				reply, err := e.run(t, nil, path.stream)
				if err != nil || reply != "ok" || e.sender.count("a") != 2 || e.sender.count("b") != 1 {
					t.Fatalf("err=%v reply=%q calls=%d/%d", err, reply, e.sender.count("a"), e.sender.count("b"))
				}
			})
		})
	}
}

// Old TestSwitchChannelDuringRetries, TestSeriesSkipDuringTheWait and
// TestSkipFallbackCarriesNoStaleError: a switch-now while the call waits to
// retry its channel moves it on at once, without waiting out the retries;
// the move carries no error, the one before it having gone out with its
// retry, and the skipped channel is marked suspect.
func TestSwitchChannelDuringRetries(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.warm("a")
	e.router.opts.Backoff = func(int) time.Duration { return time.Hour }
	e.sender.script["a"] = failing(1, 503, overloaded)
	log := noticeLog{onRetry: func(Retry) {
		if err := e.router.SwitchNow(context.Background(), owner, "b1", "m1", "a", ""); err != nil {
			t.Error(err)
		}
	}}
	reply, err := e.run(t, &log, true)
	_, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || e.sender.count("a") != 1 || e.sender.count("b") != 1 {
		t.Fatalf("err=%v reply=%q calls=%d/%d", err, reply, e.sender.count("a"), e.sender.count("b"))
	}
	if len(fallbacks) != 1 || fallbacks[0].Reason != domain.ReasonSkipped || fallbacks[0].Err != nil {
		t.Fatalf("fallbacks %+v", fallbacks)
	}
	if got := e.states.markLog(); !slices.Equal(got, []string{"failed " + hk("a")}) {
		t.Fatalf("health = %v, want [failed %s]", got, hk("a"))
	}
}

// Old TestSwitchChannelToAProvider: a switch-now to a named provider moves
// the call to that provider's channel, past the next one; a provider with
// no channel for the call's model is refused and the call goes on.
func TestSwitchChannelToAProvider(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b", "c")
	e.warm("a")
	e.router.opts.Backoff = func(int) time.Duration { return time.Hour }
	e.sender.script["a"] = failing(11, 503, overloaded)
	e.sender.script["b"] = failing(11, 503, overloaded)
	log := noticeLog{onRetry: func(Retry) {
		if err := e.router.SwitchNow(context.Background(), owner, "b1", "m1", "", "nope"); !errors.Is(err, domain.ErrUnknownChannel) {
			t.Errorf("switch to an unknown provider: %v", err)
		}
		if err := e.router.SwitchNow(context.Background(), owner, "b1", "m1", "", "c"); err != nil {
			t.Error(err)
		}
	}}
	reply, err := e.run(t, &log, true)
	if err != nil || reply != "ok" || e.sender.count("a") != 1 || e.sender.count("b") != 0 || e.sender.count("c") != 1 {
		t.Fatalf("err=%v reply=%q calls=%d/%d/%d", err, reply, e.sender.count("a"), e.sender.count("b"), e.sender.count("c"))
	}
}

// Old TestStaleSwitchRequestIsDropped: a switch request made from a
// channel the call already left neither cuts the new channel's wait nor
// gives it up.
func TestStaleSwitchRequestIsDropped(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.warm("a")
	e.router.opts.Backoff = func(int) time.Duration { return 30 * time.Millisecond }
	e.sender.script["a"] = failing(1, 503, overloaded)
	e.sender.script["b"] = failing(1, 503, overloaded)
	log := noticeLog{onRetry: func(r Retry) {
		to := "b"
		if r.Channel.Key == "b" {
			to = ""
		}
		_ = e.router.SwitchNow(context.Background(), owner, "b1", "m1", "a", to)
	}}
	reply, err := e.run(t, &log, true)
	_, fallbacks := log.snapshot()
	if err != nil || reply != "ok" || e.sender.count("a") != 1 || e.sender.count("b") != 2 || len(fallbacks) != 1 {
		t.Fatalf("err=%v reply=%q calls=%d/%d fallbacks=%+v", err, reply, e.sender.count("a"), e.sender.count("b"), fallbacks)
	}
}

// Old TestRetryAndSwitchCarryTheFailure: each retry names the failed
// call's channel, its error and the wait before it; a switch names the
// error that made the call leave.
func TestRetryAndSwitchCarryTheFailure(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a", "b")
	e.warm("a")
	e.router.opts.Backoff = func(attempt int) time.Duration { return time.Duration(attempt) * time.Millisecond }
	e.sender.script["a"] = failing(11, 503, overloaded)
	var log noticeLog
	if _, err := e.run(t, &log, true); err != nil {
		t.Fatal(err)
	}
	retries, fallbacks := log.snapshot()
	r := retries[1]
	if r.Attempt != 2 || r.MaxRetries != domain.MaxRetries || r.Channel != ref("a") || r.Delay != 2*time.Millisecond ||
		!strings.Contains(r.Err.Error(), overloaded) {
		t.Fatalf("second retry %+v", r)
	}
	if len(fallbacks) != 1 || fallbacks[0].Err == nil || !strings.Contains(fallbacks[0].Err.Error(), overloaded) {
		t.Fatalf("fallbacks %+v", fallbacks)
	}
}

// peer is another process's router over e's store: its switch-nows reach
// e's calls only through the store's Hints, which e's router watches.
func (e *bindEnv) peer(t *testing.T) *Router {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	e.router.WatchSwitches(ctx)
	return NewRouter(e.routes, e.states, e.sender, e.chats, e.creds, e.images, e.usage.log(), true, noBackoff)
}

// Old channelSkipHints (service/chat.go): a switch-now made on a process
// that does not hold the call reaches the call wherever it runs, the
// channels named by id: to the next channel, to a named provider past the
// next, or dropped when made from a channel the call already left. A
// provider the model has no channel on is refused there and publishes
// nothing; a branch with no call anywhere reaches none.
func TestSwitchNowFromAnotherProcess(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, from, to string
		want           map[domain.ChannelID]int
	}{
		{"to the next", "a", "", map[domain.ChannelID]int{"a": 1, "b": 1, "c": 0}},
		{"to a provider", "", "c", map[domain.ChannelID]int{"a": 1, "b": 0, "c": 1}},
		{"from a channel the call left", "b", "c", map[domain.ChannelID]int{"a": 2, "b": 0, "c": 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b", "c")
			e.warm("a")
			// A request that applies cuts the wait short; without it the
			// retry on a would serve after it, which the counts refuse. A
			// stale one lets the retry go after a short wait.
			wait := 5 * time.Second
			if tc.from == "b" {
				wait = 30 * time.Millisecond
			}
			e.router.opts.Backoff = func(int) time.Duration { return wait }
			e.sender.script["a"] = failing(1, 503, overloaded)
			peer := e.peer(t)
			var once sync.Once
			log := noticeLog{onRetry: func(Retry) {
				once.Do(func() {
					if err := peer.SwitchNow(context.Background(), owner, "b1", "m1", "", "nope"); !errors.Is(err, domain.ErrUnknownChannel) {
						t.Errorf("unknown provider: %v", err)
					}
					if err := peer.SwitchNow(context.Background(), owner, "b1", "m1", tc.from, tc.to); err != nil {
						t.Error(err)
					}
				})
			}}
			reply, err := e.run(t, &log, true)
			if err != nil || reply != "ok" {
				t.Fatalf("err=%v reply=%q", err, reply)
			}
			for ch, n := range tc.want {
				if got := e.sender.count(string(ch)); got != n {
					t.Fatalf("calls on %s = %d, want %d", ch, got, n)
				}
			}
			if p := e.states.publishedLog(); len(p) != 1 || p[0].Branch != "b1" {
				t.Fatalf("published %+v", p)
			}
		})
	}
	e := newBindEnv(t, "a", "b")
	if err := e.peer(t).SwitchNow(context.Background(), owner, "b1", "m1", "", ""); err != nil {
		t.Fatalf("no call anywhere: %v", err)
	}
}

// A switch with nowhere to start is the run's failure of its own kind.
func TestBindStartErrors(t *testing.T) {
	t.Parallel()
	e := newBindEnv(t, "a")
	e.states.routes["b1"] = *(&domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("a")}).Switched("k2", "")
	e.spec.Admit = "k2"
	_, err := e.router.Bind(context.Background(), e.spec)
	var ce *CallError
	if !errors.Is(err, domain.ErrNoOtherChannel) || !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureNoOtherChannel {
		t.Fatalf("switch away from the only channel: %v", err)
	}
	e.states.routes["b1"] = *(&domain.RouteState{Model: "m1", Run: "run-0", Channel: ref("a")}).Switched("k2", "zz")
	if _, err := e.router.Bind(context.Background(), e.spec); !errors.As(err, &ce) || ce.FailureKind() != runevent.FailureUnknownChannel {
		t.Fatalf("switch to an unknown provider: %v", err)
	}
}

// Skipping during a retry backoff caused by this deployment's own usage-store
// failure moves the call on without blaming the healthy channel.
func TestSwitchNowDuringInfraBackoffDoesNotBlameChannel(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		e := newBindEnv(t, "a", "b")
		e.router.opts.Backoff = func(int) time.Duration { return time.Hour }
		e.usage.beginErr = errors.New("db unavailable")
		e.usage.beginFailures = 1
		switched := false
		log := noticeLog{onRetry: func(Retry) {
			if !switched {
				switched = true
				if err := e.router.SwitchNow(t.Context(), owner, e.spec.Branch, e.spec.Model, "a", ""); err != nil {
					t.Errorf("SwitchNow: %v", err)
				}
			}
		}}
		reply, err := e.run(t, &log, true)
		_, fallbacks := log.snapshot()
		if err != nil || reply != "ok" {
			t.Fatalf("err=%v reply=%q", err, reply)
		}
		if e.sender.count("a") != 0 || e.sender.count("b") != 1 {
			t.Fatalf("sent = %v, want [b]", e.sender.channels())
		}
		if len(fallbacks) != 1 || fallbacks[0].From != ref("a") || fallbacks[0].To != ref("b") || fallbacks[0].Reason != domain.ReasonSkipped {
			t.Fatalf("fallbacks = %+v", fallbacks)
		}
		if marks := e.states.markLog(); len(marks) != 0 {
			t.Fatalf("infra-backoff switch must not blame channel: marks = %v", marks)
		}
	})
}

// A is serving, either as primary or sticky after B failed. Naming B must
// never loop back to A, even though A remains healthy for the next call.
func TestManualSwitchExhaustionAndContinue(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name      string
		order     []domain.ChannelID
		continued []string
	}{
		{"forward", []domain.ChannelID{"a", "b"}, []string{"a"}},
		{"backward", []domain.ChannelID{"b", "a"}, []string{"b", "b", "a"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnv(t, tc.order...)
			now := e.router.opts.Clock.Now()
			e.states.routes["b1"] = domain.RouteState{Model: "m1", Run: "previous", Channel: ref("a"), ServedAt: now}
			e.states.seedFailure(domain.OwnerScope(owner), hk("b"), now.Add(-time.Minute))
			e.sender.script["b"] = failing(11, 429, "Your project has exceeded its monthly spending cap.")
			e.sender.script["a"] = []reply{{hang: true}}
			e.sender.hung = make(chan string, 1)
			go func() {
				<-e.sender.hung
				if err := e.router.SwitchNow(t.Context(), owner, "b1", "m1", "a", "b"); err != nil {
					t.Error(err)
				}
			}()
			var log noticeLog
			_, err := e.run(t, &log, true)
			var ce *CallError
			if !errors.As(err, &ce) || ce.Class != domain.FailQuota || ce.Stop == nil || ce.Stop.Kind != domain.StopAllChannels {
				t.Fatalf("want monthly quota stop, got %v", err)
			}
			retries, switches := log.snapshot()
			if got := e.sender.channels(); !slices.Equal(got, []string{"a", "b", "b", "b"}) || len(retries) != 0 || len(switches) != 1 || switches[0].Reason != domain.ReasonSkipped {
				t.Fatalf("calls=%v retries=%v switches=%v", got, retries, switches)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, []string{"failed " + hk("b")}) {
				t.Fatalf("marks=%v", marks)
			}
			if err := e.router.ContinueIn(t.Context(), nil, owner, "b1", "k2", false, ""); err != nil {
				t.Fatal(err)
			}
			e.spec.Run, e.spec.Admit = "run-2", "k2"
			e.sender.sent = nil
			e.sender.script["b"] = failing(11, 503, overloaded)
			if reply, err := e.run(t, nil, true); err != nil || reply != "ok" || !slices.Equal(e.sender.channels(), tc.continued) {
				t.Fatalf("continue: %q %v calls=%v", reply, err, e.sender.channels())
			}
		})
	}
}

func TestSwitchWhileReadingResponseBody(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		status int
		marks  []string
	}{
		{"waiting for output", 200, nil},
		{"upstream error already received", 503, []string{"failed " + hk("a")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newBindEnv(t, "a", "b")
			sender := newCustomSender(e.sender)
			e.router.sender = sender
			sender.handlers["a"] = func(ctx context.Context, _ egress.Request) (*egress.Response, error) {
				return &egress.Response{Status: tc.status, Body: func(yield func([]byte, error) bool) {
					if err := e.router.SwitchNow(t.Context(), owner, "b1", "m1", "a", ""); err != nil {
						t.Error(err)
						return
					}
					<-ctx.Done()
					yield(nil, ctx.Err())
				}}, nil
			}
			if reply, err := e.run(t, nil, true); err != nil || reply != "ok" {
				t.Fatalf("reply=%q err=%v", reply, err)
			}
			if marks := e.states.markLog(); !slices.Equal(marks, tc.marks) {
				t.Fatalf("marks=%v, want %v", marks, tc.marks)
			}
		})
	}
}
