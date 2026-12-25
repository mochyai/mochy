package wsclient

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/kernel/wallclock"
	"github.com/mochyai/mochy/internal/machine/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/testkit"
)

func TestCloseCodes(t *testing.T) {
	for _, c := range []proto.CloseCode{proto.CloseRevoked, proto.CloseReplaced, proto.CloseProtocol} {
		err := closeError(c)
		if !c.Final() || err == nil || !(errors.Is(err, ErrRevoked) || errors.Is(err, ErrReplaced) || errors.Is(err, ErrProtocol)) {
			t.Errorf("%s: %v", c, err)
		}
	}
	for _, c := range []proto.CloseCode{proto.CloseUnavailable, proto.CloseReconnect, "newer"} {
		err := closeError(c)
		if c.Final() || errors.Is(err, ErrRevoked) || errors.Is(err, ErrReplaced) || errors.Is(err, ErrProtocol) {
			t.Errorf("%s: %v", c, err)
		}
	}
}

func TestJitter(t *testing.T) {
	for range 100 {
		if d := jitter(10 * time.Second); d < 5*time.Second || d > 10*time.Second {
			t.Fatalf("jitter %v outside [5s, 10s]", d)
		}
	}
}

func newTestExecutor(t *testing.T) *hostexec.Executor {
	t.Helper()
	sh := "/bin/sh"
	if runtime.GOOS == "windows" {
		sh = ""
	}
	x, err := hostexec.New(hostexec.Config{
		Dir:    t.TempDir(),
		BootID: "test-boot",
		Root:   t.TempDir(),
		Shell:  sh,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
		Clock:  wallclock.Clock{},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(x.Close)
	return x
}

func writeProto(t *testing.T, ws *websocket.Conn, m proto.Message) error {
	t.Helper()
	b, err := proto.Marshal(m)
	if err != nil {
		return err
	}
	return ws.WriteMessage(websocket.TextMessage, b)
}

func readProto(ws *websocket.Conn) (proto.Message, error) {
	_, data, err := ws.ReadMessage()
	if err != nil {
		return proto.Message{}, err
	}
	return proto.Unmarshal(data)
}

func TestRunRejectsInvalidConfig(t *testing.T) {
	x := newTestExecutor(t)
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		cfg  Config
	}{
		{"nil exec", Config{Server: "http://127.0.0.1:1", MachineID: "m1", Key: key}},
		{"empty machine id", Config{Server: "http://127.0.0.1:1", Exec: x, Key: key}},
		{"bad key", Config{Server: "http://127.0.0.1:1", MachineID: "m1", Exec: x}},
		{"bad server", Config{Server: "http://example.com", MachineID: "m1", Exec: x, Key: key}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := Run(context.Background(), tc.cfg); err == nil {
				t.Fatal("expected error for invalid config")
			}
		})
	}
}

func TestRunConnectsExecutesAndFlushesCloseOnStop(t *testing.T) {
	x := newTestExecutor(t)
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	pub := key.Public().(ed25519.PublicKey)

	var (
		gotHello  proto.Hello
		gotClose  atomic.Bool
		callEnded = make(chan proto.Chunk, 8)
		up        = websocket.Upgrader{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api"+proto.PathConnect {
			http.NotFound(w, r)
			return
		}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		nonce := []byte("0123456789abcdef0123456789abcdef")
		if err := writeProto(t, ws, proto.Message{
			Type: proto.TypeChallenge,
			Challenge: &proto.Challenge{
				Nonce: nonce,
				Min:   proto.Current,
				Max:   proto.Current,
			},
		}); err != nil {
			return
		}
		hm, err := readProto(ws)
		if err != nil || hm.Type != proto.TypeHello || hm.Hello == nil {
			return
		}
		if !ed25519.Verify(pub, domain.HelloSigningBytes(nonce, kernel.MachineID(hm.Hello.MachineID), domain.ProtocolVersion(hm.Hello.Version)), hm.Hello.Sig) {
			return
		}
		gotHello = *hm.Hello
		if err := writeProto(t, ws, proto.Message{
			Type:    proto.TypeWelcome,
			Welcome: &proto.Welcome{Epoch: 1, Version: proto.Current, MaxMessageBytes: proto.MinMessageBytes},
		}); err != nil {
			return
		}
		// Dispatch a world.ensure call to verify round-trip execution and acks.
		payload, _ := json.Marshal(hostexec.EnsureReq{Key: "w1"})
		if err := writeProto(t, ws, proto.Message{
			Type: proto.TypeCall,
			Call: &proto.Call{ID: "c1", Kind: hostexec.OpWorldEnsure, Payload: payload, Epoch: 1, TimeoutMS: 10000},
		}); err != nil {
			return
		}
		for {
			m, err := readProto(ws)
			if err != nil {
				return
			}
			switch m.Type {
			case proto.TypeChunk:
				_ = writeProto(t, ws, proto.Message{Type: proto.TypeAck, Ack: &proto.Ack{ID: m.Chunk.ID, Seq: m.Chunk.Seq}})
				if m.Chunk.End != nil {
					callEnded <- *m.Chunk
				}
			case proto.TypeClose:
				if m.Close != nil && m.Close.Code == proto.CloseReconnect {
					gotClose.Store(true)
				}
				return
			}
		}
	}))
	defer srv.Close()

	var (
		mu     sync.Mutex
		states []State
	)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			Server:        srv.URL,
			MachineID:     "m-1",
			Key:           key,
			Exec:          x,
			WorkDir:       t.TempDir(),
			Hostname:      "devbox",
			ClientVersion: "1.2.3",
			Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
			Clock:         wallclock.Clock{},
			OnState: func(st State, _ error) {
				mu.Lock()
				states = append(states, st)
				mu.Unlock()
			},
		})
	}()

	select {
	case ch := <-callEnded:
		if ch.End.Outcome != proto.OutcomeCompleted {
			t.Fatalf("call outcome = %+v", ch.End)
		}
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("timed out waiting for call completion")
	}

	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	testkit.Eventually(t, "CloseReconnect frame on graceful stop", testkit.Patience, func() bool {
		return gotClose.Load()
	})
	if x.Active() != 0 {
		t.Fatalf("Active() after stop = %d, want 0", x.Active())
	}
	if !gotHello.Capabilities.Exec || !gotHello.Capabilities.FS || !gotHello.Capabilities.Process || !gotHello.Capabilities.HTTPRelay || !gotHello.Capabilities.Preview {
		t.Fatalf("unexpected capabilities: %+v", gotHello.Capabilities)
	}
	if gotHello.Meta.Hostname != "devbox" || gotHello.Meta.DaemonVersion != "1.2.3" {
		t.Fatalf("unexpected meta: %+v", gotHello.Meta)
	}
	mu.Lock()
	gotStates := slices.Clone(states)
	mu.Unlock()
	wantStates := []State{StateConnecting, StateConnected, StateStopped}
	if !slices.Equal(gotStates, wantStates) {
		t.Fatalf("states = %v, want %v", gotStates, wantStates)
	}
}

func TestRunReconnectsAfterTransientClose(t *testing.T) {
	x := newTestExecutor(t)
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	var (
		conns  atomic.Int32
		second = make(chan struct{})
		up     = websocket.Upgrader{}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer ws.Close()
		n := conns.Add(1)
		_ = writeProto(t, ws, proto.Message{
			Type:      proto.TypeChallenge,
			Challenge: &proto.Challenge{Nonce: []byte("0123456789abcdef0123456789abcdef"), Min: proto.Current, Max: proto.Current},
		})
		if _, err := readProto(ws); err != nil {
			return
		}
		_ = writeProto(t, ws, proto.Message{
			Type:    proto.TypeWelcome,
			Welcome: &proto.Welcome{Epoch: int64(n), Version: proto.Current, MaxMessageBytes: proto.MinMessageBytes},
		})
		if n == 1 {
			_ = writeProto(t, ws, proto.Message{
				Type:  proto.TypeClose,
				Close: &proto.Close{Code: proto.CloseReconnect, Reason: "restarting"},
			})
			return
		}
		close(second)
		for {
			if _, err := readProto(ws); err != nil {
				return
			}
		}
	}))
	defer srv.Close()

	var (
		mu     sync.Mutex
		states []State
	)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Run(ctx, Config{
			Server:    srv.URL,
			MachineID: "m-1",
			Key:       key,
			Exec:      x,
			Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
			Timings:   Timings{MinBackoff: 10 * time.Millisecond, MaxBackoff: 20 * time.Millisecond},
			OnState: func(st State, _ error) {
				mu.Lock()
				states = append(states, st)
				mu.Unlock()
			},
		})
	}()

	select {
	case <-second:
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("timed out waiting for reconnect")
	}
	testkit.Eventually(t, "second connected state", testkit.Patience, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(states) >= 4
	})
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("Run = %v, want context.Canceled", err)
	}
	mu.Lock()
	gotStates := slices.Clone(states)
	mu.Unlock()
	wantStates := []State{StateConnecting, StateConnected, StateReconnecting, StateConnected, StateStopped}
	if !slices.Equal(gotStates, wantStates) {
		t.Fatalf("states = %v, want %v", gotStates, wantStates)
	}
}

func TestRunStopsImmediatelyOnFinalClose(t *testing.T) {
	cases := []struct {
		name string
		code proto.CloseCode
		want error
	}{
		{"revoked", proto.CloseRevoked, ErrRevoked},
		{"replaced", proto.CloseReplaced, ErrReplaced},
		{"protocol", proto.CloseProtocol, ErrProtocol},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			x := newTestExecutor(t)
			key, err := NewKey()
			if err != nil {
				t.Fatal(err)
			}
			var attempts atomic.Int32
			up := websocket.Upgrader{}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				attempts.Add(1)
				ws, err := up.Upgrade(w, r, nil)
				if err != nil {
					return
				}
				defer ws.Close()
				_ = writeProto(t, ws, proto.Message{
					Type:  proto.TypeClose,
					Close: &proto.Close{Code: tc.code, Reason: string(tc.code)},
				})
			}))
			defer srv.Close()

			var stoppedErr error
			err = Run(context.Background(), Config{
				Server:    srv.URL,
				MachineID: "m-1",
				Key:       key,
				Exec:      x,
				Logger:    slog.New(slog.NewTextHandler(io.Discard, nil)),
				OnState: func(st State, err error) {
					if st == StateStopped {
						stoppedErr = err
					}
				},
			})
			if !errors.Is(err, tc.want) {
				t.Fatalf("Run = %v, want %v", err, tc.want)
			}
			if !errors.Is(stoppedErr, tc.want) {
				t.Fatalf("StateStopped err = %v, want %v", stoppedErr, tc.want)
			}
			if got := attempts.Load(); got != 1 {
				t.Fatalf("attempts = %d, want 1 (must not reconnect on %s)", got, tc.code)
			}
		})
	}
}
