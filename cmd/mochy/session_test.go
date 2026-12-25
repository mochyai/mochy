package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/app"
	machinesql "github.com/mochyai/mochy/internal/machine/data/sql"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
	"github.com/mochyai/mochy/internal/machine/ws"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
)

type plainSealer struct{}

func (plainSealer) Seal(domain.CallID, http.Header) (domain.SealedHeaders, error) { return nil, nil }
func (plainSealer) Open(domain.CallID, domain.SealedHeaders) (http.Header, error) { return nil, nil }

// realServer is the daemon WebSocket over a SQLite machine store.
type realServer struct {
	svc *app.Service
	url string
}

func newRealServer(t *testing.T) *realServer {
	t.Helper()
	db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), []store.Migrations{machinesql.Migrations()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	st := machinesql.New(db)
	v := domain.ProtocolVersion(proto.Current)
	svc, err := app.New(app.Config{Tx: db, Bind: st.Bind, Reader: st, Wakeups: st, Sealer: plainSealer{}, Holds: db.Process(),
		Clock: wallclock.Clock{}, Supported: domain.Supported{Min: v, Max: v}})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.Handle("/api/", http.StripPrefix("/api", ws.Handler(ws.Config{Service: svc, Clock: wallclock.Clock{},
		MaxMessageBytes: proto.MinMessageBytes, Log: slog.Default()})))
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return &realServer{svc: svc, url: srv.URL}
}

// paired pairs a fresh key for alice and saves it as this client's.
func (s *realServer) paired(t *testing.T) (*config, ed25519.PrivateKey) {
	t.Helper()
	ctx := context.Background()
	pub, priv, _ := ed25519.GenerateKey(rand.Reader)
	sp, err := s.svc.StartPairing(ctx, domain.PublicKey(pub), domain.Metadata{Hostname: "box"}, "ip")
	if err != nil {
		t.Fatal(err)
	}
	if err := s.svc.ApprovePairing(ctx, kernel.Principal{Owner: "alice"}, "a", app.PairRef{Code: string(sp.Code)}, "box"); err != nil {
		t.Fatal(err)
	}
	id, err := s.svc.FinalizePairing(ctx, sp.ID, ed25519.Sign(priv, domain.PairSigningBytes(sp.ID, domain.PairActionFinalize)))
	if err != nil {
		t.Fatal(err)
	}
	cfg := &config{Server: s.url, MachineID: string(id), Name: "box"}
	if err := commitPairing(cfg, priv); err != nil {
		t.Fatal(err)
	}
	return cfg, priv
}

func (s *realServer) online(t *testing.T, id string) bool {
	st, err := s.svc.GetStatus(context.Background(), "alice", kernel.MachineID(id))
	if err != nil {
		t.Fatal(err)
	}
	return st.Presence == domain.PresenceOnline
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}
func (b *syncBuffer) String() string { b.mu.Lock(); defer b.mu.Unlock(); return b.b.String() }

// useStubShell isolates Unix tests from the host's real login shell profile.
func useStubShell(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	sh := filepath.Join(t.TempDir(), "stub-shell")
	script := "#!/bin/sh\nif [ \"$1\" = \"-i\" ] && [ \"$2\" = \"-l\" ] && [ \"$3\" = \"-c\" ]; then exec /bin/sh -c \"$4\"; fi\nexec /bin/sh \"$@\"\n"
	if err := os.WriteFile(sh, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SHELL", sh)
}

func runClient(t *testing.T, cfg *config, key ed25519.PrivateKey) (cancel func() error, log *syncBuffer) {
	t.Helper()
	log = &syncBuffer{}
	ctx, stop := context.WithCancel(context.Background())
	c, err := newClient(ctx, cfg, key, t.TempDir(), slog.New(slog.NewTextHandler(log, nil)))
	if err != nil {
		stop()
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- c.run(ctx) }()
	return func() error { stop(); return <-done }, log
}

func until(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(d); !ok(); {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// The client connects, comes online, runs the server's call and reports
// it; Ctrl-C stops it and its machine goes offline.
func TestClientConnectsAndRunsCalls(t *testing.T) {
	useStubShell(t)
	t.Setenv("MOCHY_HOME", t.TempDir())
	s := newRealServer(t)
	cfg, key := s.paired(t)
	stop, _ := runClient(t, cfg, key)
	until(t, "online", 10*time.Second, func() bool { return s.online(t, cfg.MachineID) })
	body, end, err := invoke(s.svc, cfg.MachineID, "world.ensure", `{"key":"w1"}`)
	if err != nil || end.Kind != domain.OutcomeCompleted || !strings.Contains(body, `"inc"`) {
		t.Fatalf("ensure = %q %+v %v", body, end, err)
	}
	if err := stop(); !errors.Is(err, context.Canceled) {
		t.Fatalf("run = %v", err)
	}
	until(t, "offline", 10*time.Second, func() bool { return !s.online(t, cfg.MachineID) })
}

func invoke(svc *app.Service, id, kind, payload string) (string, domain.Outcome, error) {
	var body []byte
	for ch, err := range svc.Invoke(context.Background(), app.InvokeRequest{Owner: "alice", Machine: kernel.MachineID(id),
		CallID: domain.CallID("c" + strings.ReplaceAll(time.Now().Format("150405.000000000"), ".", "")),
		Op:     domain.Op{Kind: domain.OpKind(kind), Payload: []byte(payload)}, Deadline: time.Now().Add(30 * time.Second)}) {
		if err != nil {
			return "", domain.Outcome{}, err
		}
		body = append(body, ch.Data...)
		if ch.End != nil {
			return string(body), *ch.End, nil
		}
	}
	return string(body), domain.Outcome{}, errors.New("no end")
}

// A revoked machine stops the client and forgets its pairing, keeping the
// server so running again pairs anew.
func TestServeRevokedForgetsPairingKeepsServer(t *testing.T) {
	useStubShell(t)
	dir := t.TempDir()
	t.Setenv("MOCHY_HOME", dir)
	s := newRealServer(t)
	cfg, key := s.paired(t)
	if err := s.svc.RevokeMachine(context.Background(), kernel.Principal{Owner: "alice"}, kernel.MachineID(cfg.MachineID)); err != nil {
		t.Fatal(err)
	}
	devNull, _ := os.Open(os.DevNull)
	defer devNull.Close()
	oldErr := os.Stderr
	os.Stderr = devNull
	err := serve(context.Background(), cfg, key, t.TempDir(), false)
	os.Stderr = oldErr
	if !errors.Is(err, errRevoked) {
		t.Fatalf("serve = %v", err)
	}
	after, _, err := loadConfig()
	if !errors.Is(err, errNotPaired) || after.Server != s.url || after.MachineID != "" {
		t.Fatalf("after revoke: %+v %v", after, err)
	}
	if keys, _ := filepath.Glob(filepath.Join(dir, "key*")); len(keys) != 0 {
		t.Fatalf("revoked key kept: %v", keys)
	}
}

// A server that does not speak this client's version stops it with the
// upgrade message, and the pairing and key stay.
func TestServeProtocolMismatchKeepsTheKey(t *testing.T) {
	useStubShell(t)
	dir := t.TempDir()
	t.Setenv("MOCHY_HOME", dir)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		b, _ := proto.Marshal(proto.Message{Type: proto.TypeChallenge, Challenge: &proto.Challenge{Nonce: make([]byte, 32),
			Min: proto.Version{Major: 1, Minor: 99}, Max: proto.Version{Major: 1, Minor: 99}}})
		_ = c.WriteMessage(websocket.TextMessage, b)
		_, _, _ = c.ReadMessage()
	}))
	t.Cleanup(srv.Close)
	cfg := &config{Server: srv.URL, MachineID: "m1", Name: "box"}
	_, priv, _ := ed25519.GenerateKey(rand.Reader)
	if err := commitPairing(cfg, priv); err != nil {
		t.Fatal(err)
	}
	devNull, _ := os.Open(os.DevNull)
	defer devNull.Close()
	oldErr := os.Stderr
	os.Stderr = devNull
	err := serve(context.Background(), cfg, priv, t.TempDir(), false)
	os.Stderr = oldErr
	if !errors.Is(err, errProtocol) || !strings.Contains(err.Error(), "Settings → Devices") {
		t.Fatalf("serve = %v", err)
	}
	if after, key, err := loadConfig(); err != nil || after.MachineID != "m1" || key == nil {
		t.Fatalf("pairing after a protocol close: %+v %v", after, err)
	}
}

// Terminal wsclient errors map to CLI user-facing errors; other errors pass through.
func TestMapRunError(t *testing.T) {
	cases := []struct {
		in   error
		want error
	}{
		{wsclient.ErrRevoked, errRevoked},
		{wsclient.ErrReplaced, errReplaced},
		{wsclient.ErrProtocol, errProtocol},
	}
	for _, tc := range cases {
		if got := mapRunError(tc.in); !errors.Is(got, tc.want) {
			t.Errorf("mapRunError(%v) = %v, want %v", tc.in, got, tc.want)
		}
	}
	other := errors.New("boom")
	if got := mapRunError(other); !errors.Is(got, other) {
		t.Errorf("mapRunError(other) = %v, want %v", got, other)
	}
}
