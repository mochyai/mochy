package main

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

// fakePairServer answers the pairing endpoints. pollReplies is consumed in
// order (status code, body); the last one repeats.
type fakePairServer struct {
	expiresIn   int
	verifyURL   string
	devicesURL  string
	pollReplies []pollReply
	starts      atomic.Int32
	polls       atomic.Int32
	finalized   atomic.Int32
	pub         atomic.Pointer[ed25519.PublicKey]
}

type pollReply struct {
	status int
	body   any
}

var confirmedAlice = pollReply{http.StatusOK, proto.PairPollResponse{Status: proto.PairConfirmed, AccountLabel: "alice@example.com", MachineName: "laptop"}}

func (s *fakePairServer) start(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	reply := func(w http.ResponseWriter, status int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(body)
	}
	mux.HandleFunc("/api/machine/v1/pair/start", func(w http.ResponseWriter, r *http.Request) {
		var req proto.PairStartRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		pub := ed25519.PublicKey(req.PublicKey)
		s.pub.Store(&pub)
		s.starts.Add(1)
		reply(w, http.StatusOK, proto.PairStartResponse{PairID: "p1", Code: "ABCD-EFGH", ExpiresIn: s.expiresIn, VerifyURL: s.verifyURL, DevicesURL: s.devicesURL})
	})
	mux.HandleFunc("/api/machine/v1/pair/poll", func(w http.ResponseWriter, r *http.Request) {
		i := int(s.polls.Add(1)) - 1
		pr := s.pollReplies[min(i, len(s.pollReplies)-1)]
		reply(w, pr.status, pr.body)
	})
	mux.HandleFunc("/api/machine/v1/pair/finalize", func(w http.ResponseWriter, r *http.Request) {
		var req proto.PairSignedRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !ed25519.Verify(*s.pub.Load(), domain.PairSigningBytes("p1", domain.PairActionFinalize), req.Sig) {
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

func setupPair(t *testing.T, answer string) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("MOCHY_HOME", dir)
	oldPoll, oldTTL, oldIn, oldOut, oldErr := pollInterval, defaultPairTTL, stdin, os.Stdout, os.Stderr
	oldOpen, oldCopy := openBrowser, copyToClipboard
	pollInterval = 10 * time.Millisecond
	stdin = strings.NewReader(answer)
	devNull, _ := os.Open(os.DevNull)
	os.Stdout, os.Stderr = devNull, devNull // keep the instructions out of test output
	// Never touch the real browser or clipboard.
	openBrowser = func(string) error { return errors.New("no browser in tests") }
	copyToClipboard = func(string) error { return errors.New("no clipboard in tests") }
	t.Cleanup(func() {
		pollInterval, defaultPairTTL, stdin, os.Stdout, os.Stderr = oldPoll, oldTTL, oldIn, oldOut, oldErr
		openBrowser, copyToClipboard = oldOpen, oldCopy
		devNull.Close()
	})
	return dir
}

func assertPairedAs(t *testing.T, dir, server string) {
	t.Helper()
	cfg, key, err := loadConfig()
	if err != nil || cfg.MachineID != "m-new" || cfg.Server != server || cfg.Name != "laptop" || key == nil {
		t.Fatalf("config = %+v %v", cfg, err)
	}
	keys, _ := filepath.Glob(filepath.Join(dir, "key*"))
	if len(keys) != 1 {
		t.Fatalf("exactly one key file must remain: %v", keys)
	}
}

func TestPair_HappyPathWithLocalConfirmation(t *testing.T) {
	dir := setupPair(t, "y\n")
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{
		{http.StatusOK, proto.PairPollResponse{Status: proto.PairPending}},
		confirmedAlice,
	}}
	url := s.start(t)
	if _, _, err := pair(context.Background(), url, pairOptions{}); err != nil {
		t.Fatal(err)
	}
	assertPairedAs(t, dir, url)
}

func TestPair_LocalRefusalSavesNothing(t *testing.T) {
	dir := setupPair(t, "n\n")
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{confirmedAlice}}
	if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("pair = %v", err)
	}
	if s.finalized.Load() != 0 {
		t.Fatal("refused pairing must not finalize")
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("refused pairing left files: %v", entries)
	}
}

func TestPair_YesRequiresAccount(t *testing.T) {
	setupPair(t, "")
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{confirmedAlice}}
	url := s.start(t)
	if _, _, err := pair(context.Background(), url, pairOptions{yes: true}); err == nil || !strings.Contains(err.Error(), "--account") {
		t.Fatalf("pair --yes without --account = %v", err)
	}
	if s.polls.Load() != 0 {
		t.Fatal("must fail before contacting the server")
	}
}

func TestPair_YesWithMatchingAccount(t *testing.T) {
	dir := setupPair(t, "") // no prompt is read
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{confirmedAlice}}
	url := s.start(t)
	if _, _, err := pair(context.Background(), url, pairOptions{yes: true, account: "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	assertPairedAs(t, dir, url)
}

func TestPair_AccountMismatchRefused(t *testing.T) {
	for _, yes := range []bool{true, false} {
		dir := setupPair(t, "y\n")
		s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{confirmedAlice}}
		_, _, err := pair(context.Background(), s.start(t), pairOptions{yes: yes, account: "bob@example.com"})
		if err == nil || !strings.Contains(err.Error(), "alice@example.com") {
			t.Fatalf("yes=%v: pair = %v", yes, err)
		}
		if s.finalized.Load() != 0 {
			t.Fatal("mismatched account must not finalize")
		}
		if entries, _ := os.ReadDir(dir); len(entries) != 0 {
			t.Fatalf("left files: %v", entries)
		}
	}
}

func TestPair_RetriesTransientPollErrors(t *testing.T) {
	dir := setupPair(t, "y\n")
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{
		{http.StatusBadGateway, map[string]string{}},
		{http.StatusServiceUnavailable, map[string]string{"error": "db down"}},
		{http.StatusTooManyRequests, map[string]string{"error": "slow down"}},
		confirmedAlice,
	}}
	url := s.start(t)
	if _, _, err := pair(context.Background(), url, pairOptions{}); err != nil {
		t.Fatalf("transient poll errors must be retried: %v", err)
	}
	if n := s.polls.Load(); n != 4 {
		t.Fatalf("polls = %d", n)
	}
	assertPairedAs(t, dir, url)
}

func TestPair_PermanentPollErrorStops(t *testing.T) {
	setupPair(t, "y\n")
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{{http.StatusNotFound, map[string]string{"error": "pairing not found"}}}}
	_, _, err := pair(context.Background(), s.start(t), pairOptions{})
	if err == nil || !strings.Contains(err.Error(), "pairing not found") {
		t.Fatalf("pair = %v", err)
	}
	if n := s.polls.Load(); n != 1 {
		t.Fatalf("a 404 is an answer, not a transient error: %d polls", n)
	}
}

func TestPair_TransientErrorsUntilExpiry(t *testing.T) {
	setupPair(t, "y\n")
	s := &fakePairServer{expiresIn: 1, pollReplies: []pollReply{{http.StatusServiceUnavailable, map[string]string{"error": "db down"}}}}
	start := time.Now()
	_, _, err := pair(context.Background(), s.start(t), pairOptions{})
	if err == nil || !strings.Contains(err.Error(), "expired") || !strings.Contains(err.Error(), "db down") {
		t.Fatalf("pair = %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatalf("expiry not honored: %s", time.Since(start))
	}
}

// A server that announces no expiry must not make the code expire at once.
func TestPair_ZeroExpiresInUsesDefault(t *testing.T) {
	dir := setupPair(t, "y\n")
	s := &fakePairServer{expiresIn: 0, pollReplies: []pollReply{
		{http.StatusOK, proto.PairPollResponse{Status: proto.PairPending}},
		confirmedAlice,
	}}
	url := s.start(t)
	if _, _, err := pair(context.Background(), url, pairOptions{}); err != nil {
		t.Fatalf("ExpiresIn 0: %v", err)
	}
	assertPairedAs(t, dir, url)
}

func TestPair_ContextCancelStopsPolling(t *testing.T) {
	setupPair(t, "y\n")
	s := &fakePairServer{expiresIn: 600, pollReplies: []pollReply{{http.StatusOK, proto.PairPollResponse{Status: proto.PairPending}}}}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, _, err := pair(ctx, s.start(t), pairOptions{}); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("pair = %v", err)
	}
}

// Re-pairing over an existing pairing: until the new config is written the
// old one keeps working, and afterwards only the new key remains.
func TestCommitPairing_CrashSafeOrdering(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MOCHY_HOME", dir)
	oldKey, _ := wsclient.NewKey()
	if err := commitPairing(&config{Server: "https://x.com", MachineID: "m-old"}, oldKey); err != nil {
		t.Fatal(err)
	}

	// Crash after the new key file was written, before config.json.
	newK, _ := wsclient.NewKey()
	if err := os.WriteFile(filepath.Join(dir, "key-m-new"), newK.Seed(), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, key, err := loadConfig()
	if err != nil || cfg.MachineID != "m-old" || !key.Equal(oldKey) {
		t.Fatalf("old pairing must survive a crash before the commit: %+v %v", cfg, err)
	}

	// The real commit switches config and key together and removes the old key.
	if err := commitPairing(&config{Server: "https://x.com", MachineID: "m-new"}, newK); err != nil {
		t.Fatal(err)
	}
	cfg, key, err = loadConfig()
	if err != nil || cfg.MachineID != "m-new" || !key.Equal(newK) {
		t.Fatalf("after commit: %+v %v", cfg, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "key-m-old")); !os.IsNotExist(err) {
		t.Fatal("old key must be removed after the commit")
	}
}

func TestLoadConfig_LegacyKeyAndBadKeyFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("MOCHY_HOME", dir)
	k, _ := wsclient.NewKey()
	// Layout written by earlier releases: no key_file, key in "key".
	_ = os.WriteFile(filepath.Join(dir, "key"), k.Seed(), 0o600)
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"server":"https://x.com","machine_id":"m-1"}`), 0o600)
	if _, key, err := loadConfig(); err != nil || !key.Equal(k) {
		t.Fatalf("legacy layout = %v", err)
	}
	_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte(`{"server":"https://x.com","machine_id":"m-1","key_file":"../../etc/passwd"}`), 0o600)
	if _, _, err := loadConfig(); err == nil {
		t.Fatal("key_file outside the config dir must be refused")
	}
	if err := commitPairing(&config{Server: "https://x.com", MachineID: "../evil"}, k); err == nil {
		t.Fatal("a machine id that is not a plain file name must be refused")
	}
}

// An error status carries the server's message when the body is the JSON
// error shape; any other body leaves only the status.
func TestPostJSONErrorBodies(t *testing.T) {
	for _, tc := range []struct {
		name, body, want string
		status           int
	}{
		{"json message", `{"error":"expired"}`, "expired (HTTP 410)", http.StatusGone},
		{"html page", `<html>bad gateway</html>`, "HTTP 502", http.StatusBadGateway},
		{"empty body", ``, "HTTP 503", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer srv.Close()
			_, err := wsclient.StartPair(t.Context(), httpClient, srv.URL, version)
			var se *wsclient.HTTPStatusError
			if !errors.As(err, &se) || se.Status != tc.status || se.Error() != tc.want {
				t.Fatalf("StartPair = %v, want %q with status %d", err, tc.want, tc.status)
			}
		})
	}
}

func TestTransient(t *testing.T) {
	for err, want := range map[error]bool{
		&wsclient.HTTPStatusError{Status: 500}:              true,
		&wsclient.HTTPStatusError{Status: 503}:              true,
		&wsclient.HTTPStatusError{Status: 429}:              true,
		&wsclient.HTTPStatusError{Status: 404}:              false,
		&wsclient.HTTPStatusError{Status: 401}:              false,
		&wsclient.HTTPStatusError{Status: 400}:              false,
		errors.New("connection refused"):                    true,
		&json.SyntaxError{}:                                 false,
		&wsclient.HTTPStatusError{Status: 409, Msg: "conf"}: false,
	} {
		if got := wsclient.Transient(err); got != want {
			t.Errorf("Transient(%v) = %v, want %v", err, got, want)
		}
	}
}

func TestValidateVerifyURL(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{"https://app.example.com/devices/pair?token=abc", true},
		{"HTTPS://app.example.com/pair", true},
		{"http://127.0.0.1:8080/pair?token=abc", true},
		{"http://[::1]:8080/pair?token=abc", true},
		{"http://localhost:3000/pair", true},
		{"http://LOCALHOST/pair", true},
		{"http://example.com/pair", false},
		{"http://localhost.evil.com/pair", false},
		{"http://192.168.1.10/pair", false},
		{"file:///etc/passwd", false},
		{"javascript:alert(1)", false},
		{"smb://host/share", false},
		{"https://user:pass@app.example.com/pair", false},
		{"", false},
	}
	for _, tc := range cases {
		err := validateVerifyURL(tc.raw)
		if (err == nil) != tc.want {
			t.Errorf("validateVerifyURL(%q) = %v, want valid=%v", tc.raw, err, tc.want)
		}
	}
}

func TestPair_RejectsUnsafeVerifyURLAndHidesTokenFromArgv(t *testing.T) {
	t.Run("unsafe scheme never opens browser", func(t *testing.T) {
		setupPair(t, "y\n")
		var opened atomic.Int32
		openBrowser = func(string) error {
			opened.Add(1)
			return nil
		}
		s := &fakePairServer{
			expiresIn:   600,
			verifyURL:   "file:///etc/passwd",
			pollReplies: []pollReply{confirmedAlice},
		}
		if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err != nil {
			t.Fatal(err)
		}
		if opened.Load() != 0 {
			t.Fatalf("openBrowser called %d times for file:// URL, want 0", opened.Load())
		}
	})

	t.Run("valid https URL opens single-use loopback redirector without token in argv", func(t *testing.T) {
		setupPair(t, "")
		const secretToken = "pair-secret-token-xyz"
		const wantTarget = "https://app.example.com/devices/pair?token=" + secretToken
		var gotLaunchURL string
		var gotLocation string
		var gotCacheControl string
		var secondStatus int

		noRedirectClient := &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
		openBrowser = func(u string) error {
			gotLaunchURL = u
			resp, err := noRedirectClient.Get(u)
			if err != nil {
				return err
			}
			resp.Body.Close()
			gotLocation = resp.Header.Get("Location")
			gotCacheControl = resp.Header.Get("Cache-Control")
			if resp2, err := noRedirectClient.Get(u); err == nil {
				secondStatus = resp2.StatusCode
				resp2.Body.Close()
			} else {
				secondStatus = http.StatusGone // listener already closed after single use
			}
			return nil
		}
		confirmedViaLink := pollReply{http.StatusOK, proto.PairPollResponse{
			Status:       proto.PairConfirmed,
			AccountLabel: "alice@example.com",
			MachineName:  "laptop",
			ConfirmedVia: proto.PairViaLink,
		}}
		s := &fakePairServer{
			expiresIn:   600,
			verifyURL:   wantTarget,
			pollReplies: []pollReply{confirmedViaLink},
		}
		if _, _, err := pair(context.Background(), s.start(t), pairOptions{}); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(gotLaunchURL, secretToken) {
			t.Fatalf("pairing token leaked into browser argv URL: %q", gotLaunchURL)
		}
		if !strings.HasPrefix(gotLaunchURL, "http://127.0.0.1:") {
			t.Fatalf("launch URL = %q, want loopback redirector", gotLaunchURL)
		}
		if gotLocation != wantTarget {
			t.Fatalf("redirect Location = %q, want %q", gotLocation, wantTarget)
		}
		if gotCacheControl != "no-store" {
			t.Fatalf("redirect Cache-Control = %q, want no-store", gotCacheControl)
		}
		if secondStatus != http.StatusGone {
			t.Fatalf("second GET status = %d, want 410 Gone", secondStatus)
		}
	})
}
