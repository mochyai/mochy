package wsclient

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type pollReply struct {
	status int
	body   any
}

type fakePairServer struct {
	expiresIn   int
	pollReplies []pollReply
	polls       atomic.Int32
	finalized   atomic.Int32
	pub         atomic.Pointer[ed25519.PublicKey]
}

func (s *fakePairServer) start(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	mux.HandleFunc("/api"+proto.PathPairStart, func(w http.ResponseWriter, r *http.Request) {
		var req proto.PairStartRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		pub := ed25519.PublicKey(req.PublicKey)
		s.pub.Store(&pub)
		reply(w, http.StatusOK, proto.PairStartResponse{
			PairID: "p1", Code: "ABCD-EFGH", ExpiresIn: s.expiresIn,
		})
	})
	mux.HandleFunc("/api"+proto.PathPairPoll, func(w http.ResponseWriter, r *http.Request) {
		var req proto.PairSignedRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !ed25519.Verify(*s.pub.Load(), domain.PairSigningBytes(domain.PairingID(req.PairID), domain.PairActionPoll), req.Sig) {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "bad signature"})
			return
		}
		i := int(s.polls.Add(1)) - 1
		pr := s.pollReplies[min(i, len(s.pollReplies)-1)]
		reply(w, pr.status, pr.body)
	})
	mux.HandleFunc("/api"+proto.PathPairFinalize, func(w http.ResponseWriter, r *http.Request) {
		var req proto.PairSignedRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !ed25519.Verify(*s.pub.Load(), domain.PairSigningBytes(domain.PairingID(req.PairID), domain.PairActionFinalize), req.Sig) {
			reply(w, http.StatusUnauthorized, map[string]string{"error": "bad signature"})
			return
		}
		s.finalized.Add(1)
		reply(w, http.StatusOK, proto.PairFinalizeResponse{MachineID: "m-new"})
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestStartWaitFinalizePair(t *testing.T) {
	confirmed := pollReply{http.StatusOK, proto.PairPollResponse{
		Status: proto.PairConfirmed, AccountLabel: "alice@example.com", MachineName: "laptop",
	}}
	s := &fakePairServer{
		expiresIn: 0, // tests default 10m TTL
		pollReplies: []pollReply{
			{http.StatusOK, proto.PairPollResponse{Status: proto.PairPending}},
			confirmed,
		},
	}
	srvURL := s.start(t)
	started, err := StartPair(context.Background(), nil, srvURL+"/", "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if started.Server != srvURL || started.TTL != 10*time.Minute || started.Fingerprint == "" || started.Resp.PairID != "p1" {
		t.Fatalf("unexpected StartedPair: %+v", started)
	}

	clk := logicalclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	done := make(chan struct{})
	var (
		poll    proto.PairPollResponse
		pollErr error
	)
	go func() {
		defer close(done)
		poll, pollErr = WaitConfirmed(context.Background(), nil, clk, started, 2*time.Second, clk.Now().Add(started.TTL), nil)
	}()
	testkit.Eventually(t, "first poll timer scheduled", testkit.Patience, func() bool {
		_, ok := clk.NextDeadline()
		return ok
	})
	clk.AdvanceTo(clk.Now().Add(2 * time.Second))
	<-done
	if pollErr != nil {
		t.Fatal(pollErr)
	}
	if poll.AccountLabel != "alice@example.com" || poll.MachineName != "laptop" {
		t.Fatalf("poll = %+v", poll)
	}

	fin, err := FinalizePair(context.Background(), nil, started)
	if err != nil {
		t.Fatal(err)
	}
	if fin.MachineID != "m-new" || s.finalized.Load() != 1 {
		t.Fatalf("finalize = %+v count=%d", fin, s.finalized.Load())
	}
}

func TestWaitConfirmedTransientRetryAndReportRecovery(t *testing.T) {
	s := &fakePairServer{
		expiresIn: 60,
		pollReplies: []pollReply{
			{http.StatusBadGateway, map[string]string{}},
			{http.StatusServiceUnavailable, map[string]string{"error": "db down"}},
			{http.StatusTooManyRequests, map[string]string{"error": "slow down"}},
			{http.StatusOK, proto.PairPollResponse{Status: proto.PairPending}},
			{http.StatusOK, proto.PairPollResponse{Status: proto.PairConfirmed, AccountLabel: "alice@example.com", MachineName: "box"}},
		},
	}
	started, err := StartPair(context.Background(), nil, s.start(t), "dev")
	if err != nil {
		t.Fatal(err)
	}
	if started.TTL != 60*time.Second {
		t.Fatalf("TTL = %v, want 60s", started.TTL)
	}

	var (
		mu      sync.Mutex
		reports []error
	)
	clk := logicalclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
	done := make(chan struct{})
	var (
		poll    proto.PairPollResponse
		pollErr error
	)
	go func() {
		defer close(done)
		poll, pollErr = WaitConfirmed(context.Background(), nil, clk, started, time.Second, clk.Now().Add(started.TTL), func(e error) {
			mu.Lock()
			reports = append(reports, e)
			mu.Unlock()
		})
	}()

	for range 4 {
		testkit.Eventually(t, "poll timer scheduled", testkit.Patience, func() bool {
			_, ok := clk.NextDeadline()
			return ok
		})
		clk.AdvanceTo(clk.Now().Add(time.Second))
	}
	<-done
	if pollErr != nil || poll.Status != proto.PairConfirmed {
		t.Fatalf("WaitConfirmed = %+v, %v", poll, pollErr)
	}
	if s.polls.Load() != 5 {
		t.Fatalf("polls = %d, want 5", s.polls.Load())
	}
	mu.Lock()
	defer mu.Unlock()
	// First transient error reported once, then nil once pending succeeded.
	if len(reports) != 2 || reports[0] == nil || reports[1] != nil {
		t.Fatalf("reports = %v, want [err, nil]", reports)
	}
}

func TestWaitConfirmedPermanentErrorAndExpiry(t *testing.T) {
	t.Run("permanent 404 stops", func(t *testing.T) {
		s := &fakePairServer{
			expiresIn:   60,
			pollReplies: []pollReply{{http.StatusNotFound, map[string]string{"error": "pairing not found"}}},
		}
		started, err := StartPair(context.Background(), nil, s.start(t), "dev")
		if err != nil {
			t.Fatal(err)
		}
		clk := logicalclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		_, err = WaitConfirmed(context.Background(), nil, clk, started, time.Second, clk.Now().Add(time.Minute), nil)
		if err == nil || !strings.Contains(err.Error(), "pairing not found") {
			t.Fatalf("err = %v", err)
		}
		if s.polls.Load() != 1 {
			t.Fatalf("polls = %d, want 1", s.polls.Load())
		}
	})

	t.Run("expires with last error", func(t *testing.T) {
		s := &fakePairServer{
			expiresIn:   2,
			pollReplies: []pollReply{{http.StatusServiceUnavailable, map[string]string{"error": "db down"}}},
		}
		started, err := StartPair(context.Background(), nil, s.start(t), "dev")
		if err != nil {
			t.Fatal(err)
		}
		clk := logicalclock.New(time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC))
		done := make(chan error, 1)
		go func() {
			_, err := WaitConfirmed(context.Background(), nil, clk, started, 2*time.Second, clk.Now().Add(time.Second), nil)
			done <- err
		}()
		testkit.Eventually(t, "poll timer scheduled", testkit.Patience, func() bool {
			_, ok := clk.NextDeadline()
			return ok
		})
		clk.AdvanceTo(clk.Now().Add(2 * time.Second))
		err = <-done
		if err == nil || !strings.Contains(err.Error(), "expired") || !strings.Contains(err.Error(), "db down") {
			t.Fatalf("err = %v, want expired with db down", err)
		}
	})
}

func TestPostJSONErrorBodiesAndTransient(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"json message", `{"error":"expired"}`, "expired (HTTP 410)", http.StatusGone},
		{"unified json error prefers message", `{"error":"gone","message":"pairing expired"}`, "pairing expired (HTTP 410)", http.StatusGone},
		{"unified json error falls back to error", `{"error":"gone","message":""}`, "gone (HTTP 410)", http.StatusGone},
		{"whitespace message falls back to trimmed error", `{"error":"  bad_code  ","message":"   "}`, "bad_code (HTTP 400)", http.StatusBadRequest},
		{"whitespace both leaves status only", `{"error":"  ","message":" \t "}`, "HTTP 400", http.StatusBadRequest},
		{"malformed field types leaves status only", `{"error":123,"message":["bad"]}`, "HTTP 502", http.StatusBadGateway},
		{"html page", `<html>bad gateway</html>`, "HTTP 502", http.StatusBadGateway},
		{"empty body", ``, "HTTP 503", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			err := postJSON(t.Context(), httpClientOrDefault(nil), srv.URL, map[string]string{}, &struct{}{})
			var se *HTTPStatusError
			if !errors.As(err, &se) || se.Status != tc.status || err.Error() != tc.want {
				t.Fatalf("postJSON = %v, want %q with status %d", err, tc.want, tc.status)
			}
		})
	}

	for err, want := range map[error]bool{
		&HTTPStatusError{Status: 500}:              true,
		&HTTPStatusError{Status: 503}:              true,
		&HTTPStatusError{Status: 429}:              true,
		&HTTPStatusError{Status: 404}:              false,
		&HTTPStatusError{Status: 401}:              false,
		&HTTPStatusError{Status: 400}:              false,
		errors.New("connection refused"):           true,
		&json.SyntaxError{}:                        false,
		&HTTPStatusError{Status: 409, Msg: "conf"}: false,
	} {
		if got := Transient(err); got != want {
			t.Errorf("Transient(%v) = %v, want %v", err, got, want)
		}
	}
}
