package egress

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	machineapp "github.com/mochyai/mochy/internal/machine/app"
	machinedomain "github.com/mochyai/mochy/internal/machine/domain"
)

// fakeMachines answers Relay with err, or with a 200 whose body is body.
type fakeMachines struct {
	status    machinedomain.StatusView
	statusErr error
	err       error
	body      []error
	got       *machineapp.RelayCall
	onRelay   func(context.Context, machineapp.RelayCall) (*machineapp.Relayed, error)
}

func (f *fakeMachines) GetStatus(context.Context, kernel.OwnerID, kernel.MachineID) (machinedomain.StatusView, error) {
	if f.statusErr != nil {
		return machinedomain.StatusView{}, f.statusErr
	}
	if f.status.Presence != 0 {
		return f.status, nil
	}
	return machinedomain.StatusView{Presence: machinedomain.PresenceOnline, Capabilities: machinedomain.Capabilities{HTTPRelay: true}}, nil
}

func (f *fakeMachines) Relay(ctx context.Context, c machineapp.RelayCall) (*machineapp.Relayed, error) {
	f.got = &c
	if f.onRelay != nil {
		return f.onRelay(ctx, c)
	}
	if f.err != nil {
		return nil, f.err
	}
	return &machineapp.Relayed{Status: 200, Header: http.Header{"Connection": {"close"}, "X-Up": {"1"}},
		Body: func(yield func([]byte, error) bool) {
			if !yield([]byte("ok"), nil) {
				return
			}
			for _, err := range f.body {
				yield(nil, err)
				return
			}
		}}, nil
}

type fixedClock struct{ now time.Time }

func (c fixedClock) Now() time.Time                    { return c.now }
func (fixedClock) NewTimer(time.Duration) kernel.Timer { return nil }

var machineGuard = domain.Guard{AnyHTTP: true, MaxRequestBytes: 1 << 20, MaxHeaderBytes: 64 << 10}

func machineTarget() egress.Target {
	return egress.Target{Location: egress.LocationMachine, Owner: "alice", Machine: "m1",
		Caller: &kernel.LeaseRef{Key: "run/r1", Gen: 3}}
}

func machineRequest() egress.Request {
	return egress.Request{ID: "req1", Method: http.MethodPost, URL: "http://192.168.1.20:11434/v1/chat/completions",
		Bound: "http://192.168.1.20:11434/v1", Header: http.Header{"Content-Type": {"application/json"}, "Connection": {"keep-alive"}},
		Body: []byte("{}"), Auth: egress.Auth{Header: "Authorization", Prefix: "Bearer ", Value: kernel.NewSecret("sk-m")}}
}

// The relay gets the request with the credential applied and the
// hop-by-hop headers dropped, the caller's lease, and a deadline when ctx
// sets none; the response comes back without hop-by-hop headers.
func TestMachineSendRelaysTheRequest(t *testing.T) {
	f := &fakeMachines{}
	now := time.Date(2026, 11, 10, 0, 0, 0, 0, time.UTC)
	s := NewMachineSender(f, machineGuard, fixedClock{now})
	resp, err := s.Send(context.Background(), machineTarget(), machineRequest())
	if err != nil {
		t.Fatal(err)
	}
	c := f.got
	if c.Owner != "alice" || c.Machine != "m1" || c.Caller != (kernel.LeaseRef{Key: "run/r1", Gen: 3}) ||
		c.Request.URL != machineRequest().URL || string(c.Request.Body) != "{}" ||
		c.Header.Get("Authorization") != "Bearer sk-m" || c.Header.Get("Connection") != "" ||
		!c.Deadline.Equal(now.Add(machinedomain.RelayMaxDuration)) {
		t.Fatalf("relayed %+v", c)
	}
	if resp.Header.Get("Connection") != "" || resp.Header.Get("X-Up") != "1" {
		t.Fatalf("response header %v", resp.Header)
	}
	ctx, cancel := context.WithDeadline(context.Background(), now.Add(time.Minute))
	defer cancel()
	if _, err := s.Send(ctx, machineTarget(), machineRequest()); err != nil || !f.got.Deadline.Equal(now.Add(time.Minute)) {
		t.Fatalf("deadline %v %v", f.got.Deadline, err)
	}
}

// Nothing is relayed for a request the guard refuses or a target without
// a principal.
func TestMachineSendRefusesBeforeRelaying(t *testing.T) {
	outside := machineRequest()
	outside.URL = "http://192.168.1.20:11435/v1/chat/completions"
	unbound := machineRequest()
	unbound.Bound = ""
	noOwner := machineTarget()
	noOwner.Owner = ""
	for name, tc := range map[string]struct {
		t      egress.Target
		r      egress.Request
		reason egress.Reason
	}{
		"another port": {machineTarget(), outside, egress.ReasonInvalidRequest},
		"no bound":     {machineTarget(), unbound, egress.ReasonInvalidRequest},
		"no principal": {noOwner, machineRequest(), egress.ReasonMachineRevoked},
	} {
		f := &fakeMachines{}
		_, err := NewMachineSender(f, machineGuard, fixedClock{}).Send(context.Background(), tc.t, tc.r)
		var e *egress.Error
		if !errors.As(err, &e) || e.Reason != tc.reason || e.MaybeSent || f.got != nil {
			t.Errorf("%s: err %v relayed %v", name, err, f.got != nil)
		}
	}
}

// How a relay failure reads: what proves nothing left is not sent; the
// machine's own failures are the path's (Reason.Path), the upstream's are
// not.
func TestMachineSendClassifiesFailures(t *testing.T) {
	for _, tc := range []struct {
		name      string
		err       error
		kind      egress.Kind
		reason    egress.Reason
		maybeSent bool
	}{
		{"not owner", machinedomain.ErrNotOwner, egress.KindNotReady, egress.ReasonMachineRevoked, false},
		{"revoked", machinedomain.ErrMachineRevoked, egress.KindNotReady, egress.ReasonMachineRevoked, false},
		{"offline", fmt.Errorf("x: %w", machinedomain.ErrMachineOffline), egress.KindNotReady, egress.ReasonMachineOffline, false},
		{"no relay", machinedomain.ErrCapabilityMissing, egress.KindNotReady, egress.ReasonMachineNoRelay, false},
		{"busy", &machinedomain.RelayError{Path: true, Busy: true}, egress.KindNotReady, egress.ReasonMachineBusy, false},
		{"offline before dispatch", &machinedomain.RelayError{Path: true}, egress.KindNotReady, egress.ReasonMachineOffline, false},
		{"lost", &machinedomain.RelayError{Path: true, Sent: true}, egress.KindInterrupted, egress.ReasonExecutorLost, true},
		{"caller lost", &machinedomain.RelayError{Path: true, Sent: true, CallerLost: true}, egress.KindInterrupted, egress.ReasonCallerLost, true},
		{"upstream unreachable", &machinedomain.RelayError{Detail: "dial tcp: refused"}, egress.KindUnreachable, "", false},
		{"upstream dropped", &machinedomain.RelayError{Sent: true}, egress.KindInterrupted, "", true},
		{"store error", errors.New("db down"), egress.KindInterrupted, "", true},
	} {
		_, err := NewMachineSender(&fakeMachines{err: tc.err}, machineGuard, fixedClock{}).Send(context.Background(), machineTarget(), machineRequest())
		var e *egress.Error
		if !errors.As(err, &e) || e.Kind != tc.kind || e.Reason != tc.reason || e.MaybeSent != tc.maybeSent {
			t.Errorf("%s: %+v", tc.name, e)
		}
		if tc.reason.Path() != (tc.reason != "" && tc.reason != egress.ReasonStreamBroken) {
			t.Errorf("%s: reason %q path %v", tc.name, tc.reason, tc.reason.Path())
		}
	}
	// A body that breaks off is classified the same way, after its bytes.
	f := &fakeMachines{body: []error{&machinedomain.RelayError{Path: true, Sent: true}}}
	resp, err := NewMachineSender(f, machineGuard, fixedClock{}).Send(context.Background(), machineTarget(), machineRequest())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	var last error
	for chunk, err := range resp.Body {
		if err != nil {
			last = err
			break
		}
		got = append(got, string(chunk))
	}
	var e *egress.Error
	if len(got) != 1 || !errors.As(last, &e) || e.Reason != egress.ReasonExecutorLost {
		t.Fatalf("body %q end %v", got, last)
	}
}

// Ready treats an online or reconnecting (in-grace) computer with HTTP relay as
// ready, and refuses offline, revoked, unowned, or relay-less computers.
func TestMachineReady(t *testing.T) {
	for _, tc := range []struct {
		name      string
		status    machinedomain.StatusView
		statusErr error
		wantOK    bool
		want      egress.Reason
	}{
		{
			name:   "online with relay",
			status: machinedomain.StatusView{Presence: machinedomain.PresenceOnline, Capabilities: machinedomain.Capabilities{HTTPRelay: true}},
			wantOK: true, want: egress.ReasonReady,
		},
		{
			name:   "reconnecting with relay",
			status: machinedomain.StatusView{Presence: machinedomain.PresenceReconnecting, Capabilities: machinedomain.Capabilities{HTTPRelay: true}},
			wantOK: true, want: egress.ReasonReady,
		},
		{
			name:   "reconnecting without relay",
			status: machinedomain.StatusView{Presence: machinedomain.PresenceReconnecting},
			wantOK: false, want: egress.ReasonMachineNoRelay,
		},
		{
			name:   "offline",
			status: machinedomain.StatusView{Presence: machinedomain.PresenceOffline, Capabilities: machinedomain.Capabilities{HTTPRelay: true}},
			wantOK: false, want: egress.ReasonMachineOffline,
		},
		{
			name:   "revoked",
			status: machinedomain.StatusView{Presence: machinedomain.PresenceRevoked, Capabilities: machinedomain.Capabilities{HTTPRelay: true}},
			wantOK: false, want: egress.ReasonMachineRevoked,
		},
		{
			name:      "not owner",
			statusErr: machinedomain.ErrNotOwner,
			wantOK:    false, want: egress.ReasonMachineRevoked,
		},
		{
			name:      "lookup error",
			statusErr: errors.New("store down"),
			wantOK:    false, want: egress.ReasonMachineOffline,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := NewMachineSender(&fakeMachines{status: tc.status, statusErr: tc.statusErr}, machineGuard, fixedClock{})
			got := s.Ready(context.Background(), machineTarget())
			if got.OK != tc.wantOK || got.Reason != tc.want {
				t.Fatalf("Ready = %+v, want OK=%v Reason=%q", got, tc.wantOK, tc.want)
			}
		})
	}
}

// When ctx cancels before response headers or during body streaming,
// machine-path RelayErrors (busy, caller lost, offline before dispatch,
// executor lost) classify as their path reasons rather than being masked by
// ctx.Err(); a non-path cancellation stays KindInterrupted with MaybeSent=true.
func TestMachineSendCanceledCtxClassifiesNotSentPathBeforeCancel(t *testing.T) {
	sentinel := errors.New("first-frame redline")
	ctx, cancel := context.WithCancelCause(context.Background())
	cancel(sentinel)

	for _, tc := range []struct {
		name      string
		err       error
		kind      egress.Kind
		reason    egress.Reason
		maybeSent bool
	}{
		{
			name:      "queued in reconnect grace before cancel",
			err:       &machinedomain.RelayError{Path: true, Sent: false, InGrace: true, Detail: "machine did not reconnect before deadline"},
			kind:      egress.KindNotReady,
			reason:    egress.ReasonDispatchTimeout,
			maybeSent: false,
		},
		{
			name:      "queued after reconnect grace expired before cancel",
			err:       &machinedomain.RelayError{Path: true, Sent: false, Detail: "machine did not reconnect before deadline"},
			kind:      egress.KindNotReady,
			reason:    egress.ReasonMachineOffline,
			maybeSent: false,
		},
		{
			name:      "mid-flight disconnect before head",
			err:       &machinedomain.RelayError{Path: true, Sent: true, Detail: "machine disconnected"},
			kind:      egress.KindInterrupted,
			reason:    egress.ReasonExecutorLost,
			maybeSent: true,
		},
		{
			name:      "caller lease lost",
			err:       &machinedomain.RelayError{Path: true, Sent: true, CallerLost: true, Detail: "caller lost"},
			kind:      egress.KindInterrupted,
			reason:    egress.ReasonCallerLost,
			maybeSent: true,
		},
		{
			name:      "machine busy",
			err:       &machinedomain.RelayError{Path: true, Busy: true, Detail: "at stream limit"},
			kind:      egress.KindNotReady,
			reason:    egress.ReasonMachineBusy,
			maybeSent: false,
		},
		{
			name:      "pre-call offline sentinel under canceled ctx",
			err:       fmt.Errorf("await startup: %w", machinedomain.ErrMachineOffline),
			kind:      egress.KindNotReady,
			reason:    egress.ReasonMachineOffline,
			maybeSent: false,
		},
		{
			name:      "pre-call revoked sentinel under canceled ctx",
			err:       machinedomain.ErrMachineRevoked,
			kind:      egress.KindNotReady,
			reason:    egress.ReasonMachineRevoked,
			maybeSent: false,
		},
		{
			name:      "pre-call not owner sentinel under canceled ctx",
			err:       machinedomain.ErrNotOwner,
			kind:      egress.KindNotReady,
			reason:    egress.ReasonMachineRevoked,
			maybeSent: false,
		},
		{
			name:      "pre-call capability missing sentinel under canceled ctx",
			err:       machinedomain.ErrCapabilityMissing,
			kind:      egress.KindNotReady,
			reason:    egress.ReasonMachineNoRelay,
			maybeSent: false,
		},
		{
			name:      "dispatched request canceled before head",
			err:       sentinel,
			kind:      egress.KindInterrupted,
			reason:    "",
			maybeSent: true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeMachines{err: tc.err}
			_, err := NewMachineSender(f, machineGuard, fixedClock{}).Send(ctx, machineTarget(), machineRequest())
			var e *egress.Error
			if !errors.As(err, &e) || e.Kind != tc.kind || e.Reason != tc.reason || e.MaybeSent != tc.maybeSent {
				t.Fatalf("err = %v (%+v), want kind=%s reason=%q maybeSent=%v", err, e, tc.kind, tc.reason, tc.maybeSent)
			}
			if tc.reason == "" && !errors.Is(err, sentinel) {
				t.Fatalf("err = %v, want wrapping sentinel", err)
			}
		})
	}

	t.Run("mid-flight disconnect during body under canceled ctx preserves executor lost", func(t *testing.T) {
		bctx, bcancel := context.WithCancelCause(context.Background())
		defer bcancel(nil)
		f := &fakeMachines{body: []error{&machinedomain.RelayError{Path: true, Sent: true, Detail: "machine disconnected"}}}
		resp, err := NewMachineSender(f, machineGuard, fixedClock{}).Send(bctx, machineTarget(), machineRequest())
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		var last error
		for chunk, err := range resp.Body {
			if err != nil {
				last = err
				break
			}
			got = append(got, string(chunk))
			bcancel(sentinel)
		}
		var e *egress.Error
		if len(got) != 1 || !errors.As(last, &e) || e.Kind != egress.KindInterrupted || e.Reason != egress.ReasonExecutorLost || !e.MaybeSent {
			t.Fatalf("body %q end %v (%+v), want ReasonExecutorLost", got, last, e)
		}
	})

	t.Run("observation timeout cause forwards to RelayCall", func(t *testing.T) {
		f := &fakeMachines{}
		obs := new(egress.Observation)
		obs.SetTimeoutCause(sentinel)
		_, err := NewMachineSender(f, machineGuard, fixedClock{}).Send(
			egress.WithObservation(context.Background(), obs), machineTarget(), machineRequest())
		if err != nil {
			t.Fatal(err)
		}
		if f.got == nil || f.got.TimeoutCause == nil {
			t.Fatalf("RelayCall.TimeoutCause = %v, want non-nil pointer", f.got)
		}
		got := f.got.TimeoutCause.Load()
		if got == nil || *got != sentinel {
			t.Fatalf("RelayCall.TimeoutCause = %v, want %v", got, sentinel)
		}
	})
}

// MachineSender forwards protocol 1.4 write-completion progress to
// Observation.Wrote() before RelayHead arrives, records daemon diagnostics on
// RelayHead, and leaves WroteAt zero with WroteUnobserved=true for protocol 1.3 daemons that omit
// the progress chunk.
func TestMachineSendObservationWroteAndRelayDiagnostics(t *testing.T) {
	now := time.Date(2026, 12, 16, 0, 0, 0, 0, time.UTC)

	t.Run("proto 1.4 closes obs.Wrote before head and records relay timings", func(t *testing.T) {
		releaseHead := make(chan struct{})
		connMs, wroteMs, headMs := int64(4), int64(12), int64(85)
		f := &fakeMachines{
			onRelay: func(_ context.Context, c machineapp.RelayCall) (*machineapp.Relayed, error) {
				if c.Wrote == nil {
					t.Error("RelayCall.Wrote is nil")
				} else {
					c.Wrote <- true
				}
				<-releaseHead
				return &machineapp.Relayed{
					Status: 200, Header: http.Header{},
					RelayTiming: machinedomain.RelayTiming{ConnReused: true, ConnMs: &connMs, WroteMs: &wroteMs, HeadMs: &headMs},
				}, nil
			},
		}
		obs := new(egress.Observation)
		done := make(chan error, 1)
		go func() {
			_, err := NewMachineSender(f, machineGuard, fixedClock{now}).Send(
				egress.WithObservation(context.Background(), obs), machineTarget(), machineRequest())
			done <- err
		}()
		select {
		case <-obs.Wrote():
		case <-time.After(2 * time.Second):
			t.Fatal("obs.Wrote() did not close before RelayHead")
		}
		close(releaseHead)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		tm := obs.Timing()
		if tm.WroteUnobserved || tm.WroteAt.IsZero() || tm.HeadAt.IsZero() || tm.StartAt.IsZero() {
			t.Fatalf("timing = %+v, want StartAt/WroteAt/HeadAt with WroteUnobserved=false", tm)
		}
		if !tm.ConnReused || tm.RelayConnMs == nil || *tm.RelayConnMs != 4 || tm.RelayWroteMs == nil || *tm.RelayWroteMs != 12 || tm.RelayHeadMs == nil || *tm.RelayHeadMs != 85 {
			t.Fatalf("relay diag = %+v", tm)
		}
	})

	t.Run("proto 1.3 signals unobserved before head without fabricating WroteAt", func(t *testing.T) {
		releaseHead := make(chan struct{})
		f := &fakeMachines{
			onRelay: func(_ context.Context, c machineapp.RelayCall) (*machineapp.Relayed, error) {
				if c.Wrote == nil {
					t.Error("RelayCall.Wrote is nil")
				} else {
					c.Wrote <- false
				}
				<-releaseHead
				return &machineapp.Relayed{Status: 200, Header: http.Header{}}, nil
			},
		}
		obs := new(egress.Observation)
		done := make(chan error, 1)
		go func() {
			_, err := NewMachineSender(f, machineGuard, fixedClock{now}).Send(
				egress.WithObservation(context.Background(), obs), machineTarget(), machineRequest())
			done <- err
		}()
		select {
		case <-obs.Wrote():
		case <-time.After(2 * time.Second):
			t.Fatal("obs.Wrote() did not close on proto 1.3 unobserved fallback before RelayHead")
		}
		if tm := obs.Timing(); !tm.WroteUnobserved || !tm.WroteAt.IsZero() {
			t.Fatalf("pre-head timing = %+v, want WroteUnobserved=true WroteAt=zero", tm)
		}
		close(releaseHead)
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		tm := obs.Timing()
		if !tm.WroteUnobserved || !tm.WroteAt.IsZero() || tm.HeadAt.IsZero() {
			t.Fatalf("post-head timing = %+v, want WroteUnobserved=true WroteAt=zero HeadAt set", tm)
		}
	})

	t.Run("failed relay error preserves partial RelayTiming diagnostics", func(t *testing.T) {
		connMs, wroteMs := int64(7), int64(19)
		f := &fakeMachines{
			err: &machinedomain.RelayError{
				Sent:   true,
				Detail: "upstream reset after write",
				RelayTiming: machinedomain.RelayTiming{
					ConnReused: true,
					ConnMs:     &connMs,
					WroteMs:    &wroteMs,
				},
			},
		}
		obs := new(egress.Observation)
		_, err := NewMachineSender(f, machineGuard, fixedClock{now}).Send(
			egress.WithObservation(context.Background(), obs), machineTarget(), machineRequest())
		if err == nil {
			t.Fatal("expected relay error")
		}
		tm := obs.Timing()
		if !tm.ConnReused || tm.RelayConnMs == nil || *tm.RelayConnMs != 7 || tm.RelayWroteMs == nil || *tm.RelayWroteMs != 19 || tm.RelayHeadMs != nil {
			t.Fatalf("timing = %+v, want ConnReused=true ConnMs=7 WroteMs=19 HeadMs=nil", tm)
		}
		select {
		case <-obs.Wrote():
			t.Fatal("obs.Wrote() must stay open when relay fails without write signal")
		default:
		}
	})
}
