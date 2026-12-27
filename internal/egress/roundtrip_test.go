package egress

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

// fakeSender records the Requests it gets and answers with resp or err.
type fakeSender struct {
	got    []Request
	status int
	header http.Header
	chunks [][]byte
	tail   error
	err    error
}

func (f *fakeSender) Ready(context.Context, Target) Readiness { return Readiness{OK: true} }

func (f *fakeSender) Send(_ context.Context, _ Target, r Request) (*Response, error) {
	f.got = append(f.got, r)
	if f.err != nil {
		return nil, f.err
	}
	return &Response{Status: f.status, Header: f.header, Body: func(yield func([]byte, error) bool) {
		for _, c := range f.chunks {
			if !yield(c, nil) {
				return
			}
		}
		if f.tail != nil {
			yield(nil, f.tail)
		}
	}}, nil
}

var bearer = RequestTemplate{
	ID:      "req-1",
	BaseURL: "https://api.example.com/v1",
	Attempt: Attempt{Run: "run-1", ChannelID: "ch-1"},
	Auth:    Auth{Header: "Authorization", Prefix: "Bearer ", Value: kernel.NewSecret("sk-real")},
	Slot:    AuthSlot{Header: "Authorization", Prefix: "Bearer "},
	Header:  http.Header{"anthropic-dangerous-direct-browser-access": {"true"}},
}

func sdkRequest(t *testing.T, url, auth string) *http.Request {
	t.Helper()
	hr, err := http.NewRequest("POST", url, strings.NewReader(`{"model":"m"}`))
	if err != nil {
		t.Fatal(err)
	}
	hr.Header.Set("Content-Type", "application/json")
	if auth != "" {
		hr.Header.Set("Authorization", auth)
	}
	return hr
}

func TestRoundTripAssemblesRequest(t *testing.T) {
	f := &fakeSender{status: 200, chunks: [][]byte{[]byte("ok")}}
	var obs Observation
	rt := RoundTripper(f, Target{Location: LocationServer}, bearer, &obs)
	resp, err := rt.RoundTrip(sdkRequest(t, "https://api.example.com/v1/chat?alt=sse", "Bearer "+PlaceholderKey))
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "ok" || resp.StatusCode != 200 {
		t.Fatalf("resp = %d %q", resp.StatusCode, b)
	}
	if len(f.got) != 1 {
		t.Fatalf("Send called %d times", len(f.got))
	}
	r := f.got[0]
	if r.Header.Get("Authorization") != "" {
		t.Fatalf("placeholder slot reached Send: %v", r.Header)
	}
	if r.Header.Get("Anthropic-Dangerous-Direct-Browser-Access") != "true" || r.Header.Get("Content-Type") != "application/json" {
		t.Fatalf("header = %v", r.Header)
	}
	if r.ID != "req-1" || r.BaseURL != "https://api.example.com/v1" || r.Attempt.Run != "run-1" || r.Method != "POST" ||
		r.URL != "https://api.example.com/v1/chat?alt=sse" || string(r.Body) != `{"model":"m"}` {
		t.Fatalf("request = %+v", r)
	}
	if r.Auth.Value.Reveal() != "sk-real" {
		t.Fatalf("Auth not carried")
	}
	if !obs.Sent || obs.Status != 200 || obs.Err() != nil || obs.ErrBody != nil {
		t.Fatalf("obs = %+v", &obs)
	}
}

func TestRoundTripQuerySlot(t *testing.T) {
	f := &fakeSender{status: 200}
	tpl := RequestTemplate{Slot: AuthSlot{Query: "key"}, Auth: Auth{Header: "x-goog-api-key", Value: kernel.NewSecret("AIza")}}
	resp, err := RoundTripper(f, Target{}, tpl, nil).RoundTrip(
		sdkRequest(t, "https://g.example.com/v1:stream?alt=sse&key="+PlaceholderKey, ""))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if got := f.got[0].URL; got != "https://g.example.com/v1:stream?alt=sse" {
		t.Fatalf("URL = %q", got)
	}
}

func TestRoundTripPlaceholderMismatchNotSent(t *testing.T) {
	for _, auth := range []string{"", "Bearer sk-leaked", PlaceholderKey} {
		f := &fakeSender{status: 200}
		var obs Observation
		_, err := RoundTripper(f, Target{}, bearer, &obs).RoundTrip(sdkRequest(t, "https://a.example.com/", auth))
		var e *Error
		if !errors.As(err, &e) || e.Kind != KindBlocked || e.MaybeSent || !NotSent(err) {
			t.Fatalf("auth %q: err = %v", auth, err)
		}
		if len(f.got) != 0 || obs.Sent || obs.Err() == nil {
			t.Fatalf("auth %q: Send called or obs wrong: %d %+v", auth, len(f.got), &obs)
		}
	}
}

func TestRoundTripSecondCallRejected(t *testing.T) {
	f := &fakeSender{status: 200}
	var obs Observation
	rt := RoundTripper(f, Target{}, bearer, &obs)
	resp, err := rt.RoundTrip(sdkRequest(t, "https://a.example.com/", "Bearer "+PlaceholderKey))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	_, err = rt.RoundTrip(sdkRequest(t, "https://a.example.com/", "Bearer "+PlaceholderKey))
	if !errors.Is(err, ErrBindingUsed) || !NotSent(err) {
		t.Fatalf("second RoundTrip err = %v", err)
	}
	if len(f.got) != 1 || !obs.Sent || obs.Status != 200 || obs.Err() != nil {
		t.Fatalf("second call reached Send or changed obs: %d %+v", len(f.got), &obs)
	}
}

func TestRoundTripSendErrorObservation(t *testing.T) {
	tests := []struct {
		name string
		err  error
		sent bool
	}{
		{"not ready", &Error{Kind: KindNotReady, Reason: ReasonMachineOffline}, false},
		{"interrupted", &Error{Kind: KindInterrupted, MaybeSent: true}, true},
		{"untyped error counts as maybe sent", errors.New("boom"), true},
	}
	for _, tt := range tests {
		var obs Observation
		f := &fakeSender{err: tt.err}
		_, err := RoundTripper(f, Target{}, bearer, &obs).RoundTrip(sdkRequest(t, "https://a.example.com/", "Bearer "+PlaceholderKey))
		if err != tt.err || obs.Sent != tt.sent || obs.Err() != tt.err || obs.Status != 0 {
			t.Fatalf("%s: err=%v obs=%+v", tt.name, err, &obs)
		}
	}
}

func TestRoundTripErrBodyMirror(t *testing.T) {
	tests := []struct {
		name   string
		status int
		chunks [][]byte
		want   []byte
	}{
		{"short 429", 429, [][]byte{[]byte(`{"error":`), []byte(`"rate"}`)}, []byte(`{"error":"rate"}`)},
		{"302 mirrored", 302, [][]byte{[]byte("moved")}, []byte("moved")},
		{"200 not mirrored", 200, [][]byte{[]byte("data")}, nil},
	}
	for _, tt := range tests {
		var obs Observation
		f := &fakeSender{status: tt.status, header: http.Header{"Retry-After": {"7"}}, chunks: tt.chunks}
		resp, err := RoundTripper(f, Target{}, bearer, &obs).RoundTrip(sdkRequest(t, "https://a.example.com/", "Bearer "+PlaceholderKey))
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || !bytes.Equal(got, bytes.Join(tt.chunks, nil)) {
			t.Fatalf("%s: SDK body incomplete: %d bytes, err %v", tt.name, len(got), err)
		}
		if resp.StatusCode != tt.status || obs.Status != tt.status || obs.RetryAfter != "7" {
			t.Fatalf("%s: status %d obs %+v", tt.name, resp.StatusCode, &obs)
		}
		if !bytes.Equal(obs.ErrBody, tt.want) {
			t.Fatalf("%s: ErrBody = %d bytes, want %d", tt.name, len(obs.ErrBody), len(tt.want))
		}
	}
}

func TestRoundTripBodyStreamError(t *testing.T) {
	cut := errors.New("cut")
	var obs Observation
	f := &fakeSender{status: 200, chunks: [][]byte{[]byte("a"), []byte("b")}, tail: cut}
	resp, err := RoundTripper(f, Target{}, bearer, &obs).RoundTrip(sdkRequest(t, "https://a.example.com/", "Bearer "+PlaceholderKey))
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(resp.Body)
	if string(got) != "ab" || err != cut || obs.Err() != cut {
		t.Fatalf("got %q err %v obs.Err %v", got, err, obs.Err())
	}
	resp.Body.Close()
	if _, err := resp.Body.Read(make([]byte, 1)); err != cut {
		t.Fatalf("read after close = %v, want stream error kept", err)
	}
}

// The SDK reads the body on its own goroutine and the caller that judges a
// failure reads the observation on another, with nothing ordering the two:
// a body error recorded while the body is read must be readable then.
func TestObservationErrReadableWhileBodyIsRead(t *testing.T) {
	cut := errors.New("cut")
	var obs Observation
	f := &fakeSender{status: 200, chunks: [][]byte{[]byte("a")}, tail: cut}
	resp, err := RoundTripper(f, Target{}, bearer, &obs).RoundTrip(sdkRequest(t, "https://a.example.com/", "Bearer "+PlaceholderKey))
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var readErr error
	wg.Go(func() { _, readErr = io.Copy(io.Discard, resp.Body) })
	if got := obs.Err(); got != nil && got != cut {
		t.Errorf("obs.Err = %v, want nil or %v", got, cut)
	}
	wg.Wait()
	if readErr != cut || obs.Err() != cut {
		t.Fatalf("read err %v, obs.Err %v, want %v", readErr, obs.Err(), cut)
	}
}

func TestRoundTripCloseStopsBody(t *testing.T) {
	stopped := make(chan struct{})
	s := senderFunc(func(context.Context, Target, Request) (*Response, error) {
		return &Response{Status: 200, Body: func(yield func([]byte, error) bool) {
			defer close(stopped)
			for yield([]byte("x"), nil) {
			}
		}}, nil
	})
	resp, err := RoundTripper(s, Target{}, bearer, nil).RoundTrip(sdkRequest(t, "https://a.example.com/", "Bearer "+PlaceholderKey))
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Read(make([]byte, 1))
	resp.Body.Close()
	<-stopped
	if _, err := resp.Body.Read(make([]byte, 1)); err == nil {
		t.Fatal("read after close succeeded")
	}
}

type senderFunc func(context.Context, Target, Request) (*Response, error)

func (f senderFunc) Ready(context.Context, Target) Readiness { return Readiness{OK: true} }
func (f senderFunc) Send(ctx context.Context, t Target, r Request) (*Response, error) {
	return f(ctx, t, r)
}

func TestNotSent(t *testing.T) {
	tests := []struct {
		err  error
		want bool
	}{
		{nil, false},
		{errors.New("x"), false},
		{&Error{Kind: KindBlocked}, true},
		{&Error{Kind: KindInterrupted, MaybeSent: true}, false},
		{errors.Join(errors.New("ctx"), &Error{Kind: KindNotReady}), true},
	}
	for i, tt := range tests {
		if got := NotSent(tt.err); got != tt.want {
			t.Fatalf("case %d: NotSent(%v) = %v", i, tt.err, got)
		}
	}
}

func TestRoundTripWroteContract(t *testing.T) {
	t.Run("successful RoundTrip with non-instrumented Sender closes pre-registered waiter", func(t *testing.T) {
		var obs Observation
		wroteCh := obs.Wrote()
		f := &fakeSender{status: 200, chunks: [][]byte{[]byte("ok")}}
		resp, err := RoundTripper(f, Target{Location: LocationServer}, bearer, &obs).RoundTrip(
			sdkRequest(t, "https://api.example.com/v1/chat", "Bearer "+PlaceholderKey))
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-wroteCh:
		default:
			t.Fatal("obs.Wrote() not closed when RoundTrip returned response")
		}
		resp.Body.Close()
		tm := obs.Timing()
		if !tm.HeadSeen || !tm.WroteUnobserved || !tm.WroteAt.IsZero() {
			t.Fatalf("timing = %+v, want HeadSeen=true WroteUnobserved=true WroteAt=zero", tm)
		}
	})

	t.Run("RoundTrip error before write or head leaves Wrote open", func(t *testing.T) {
		for _, tc := range []struct {
			name string
			auth string
			s    Sender
		}{
			{"request assembly error", "Bearer sk-leaked", &fakeSender{status: 200}},
			{"send error before write", "Bearer " + PlaceholderKey, &fakeSender{err: errors.New("dial reset")}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var obs Observation
				wroteCh := obs.Wrote()
				if _, err := RoundTripper(tc.s, Target{Location: LocationServer}, bearer, &obs).RoundTrip(
					sdkRequest(t, "https://api.example.com/v1/chat", tc.auth)); err == nil {
					t.Fatal("expected RoundTrip error")
				}
				select {
				case <-wroteCh:
					t.Fatal("obs.Wrote() closed on RoundTrip error without write/head signal")
				default:
				}
				if tm := obs.Timing(); tm.WroteUnobserved || tm.HeadSeen || !tm.WroteAt.IsZero() {
					t.Fatalf("timing = %+v, want zero write/head flags", tm)
				}
			})
		}
	})

	t.Run("RoundTrip error after write, head, or unobserved signal keeps Wrote closed with timing", func(t *testing.T) {
		now := time.Date(2026, 12, 26, 0, 0, 0, 0, time.UTC)
		for _, tc := range []struct {
			name  string
			mark  func(*Observation)
			check func(*testing.T, ObservationTiming)
		}{
			{
				name: "after RecordWrote",
				mark: func(obs *Observation) { obs.RecordWrote(now) },
				check: func(t *testing.T, tm ObservationTiming) {
					if !tm.WroteAt.Equal(now) || tm.WroteUnobserved || tm.HeadSeen {
						t.Fatalf("timing = %+v, want WroteAt=%v WroteUnobserved=false HeadSeen=false", tm, now)
					}
				},
			},
			{
				name: "after RecordHead",
				mark: func(obs *Observation) { obs.RecordHead(now) },
				check: func(t *testing.T, tm ObservationTiming) {
					if !tm.HeadSeen || !tm.HeadAt.Equal(now) || tm.WroteUnobserved || !tm.WroteAt.IsZero() {
						t.Fatalf("timing = %+v, want HeadSeen=true HeadAt=%v WroteUnobserved=false WroteAt=zero", tm, now)
					}
				},
			},
			{
				name: "after MarkWroteUnobserved",
				mark: func(obs *Observation) { obs.MarkWroteUnobserved() },
				check: func(t *testing.T, tm ObservationTiming) {
					if !tm.WroteUnobserved || !tm.WroteAt.IsZero() || tm.HeadSeen {
						t.Fatalf("timing = %+v, want WroteUnobserved=true WroteAt=zero HeadSeen=false", tm)
					}
				},
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				var obs Observation
				wroteCh := obs.Wrote()
				s := senderFunc(func(ctx context.Context, _ Target, _ Request) (*Response, error) {
					tc.mark(ObservationFrom(ctx))
					return nil, errors.New("upstream reset")
				})
				if _, err := RoundTripper(s, Target{Location: LocationServer}, bearer, &obs).RoundTrip(
					sdkRequest(t, "https://api.example.com/v1/chat", "Bearer "+PlaceholderKey)); err == nil {
					t.Fatal("expected RoundTrip error")
				}
				select {
				case <-wroteCh:
				default:
					t.Fatal("obs.Wrote() not closed after transport signal")
				}
				tc.check(t, obs.Timing())
			})
		}
	})
}
