//go:build darwin || linux || windows

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
)

func TestWindowTitleFor(t *testing.T) {
	t.Parallel()
	const def = "https://mochy.example.com"
	tests := []struct {
		name   string
		mode   shellMode
		url    string
		defURL string
		onCard bool
		cm     cardMode
		want   string
	}{
		{"local", modeLocal, def, def, false, "", "Mochy · 本地独立"},
		{"web default", modeWeb, def, def, false, "", "Mochy"},
		{"web custom", modeWeb, "https://selfhost.example.org:8443", def, false, "", "Mochy · selfhost.example.org:8443"},
		{"web empty setup", modeWeb, "", def, true, cardModeSetup, "Mochy"},
		{"web no default", modeWeb, "https://selfhost.example.org", "", false, "", "Mochy · selfhost.example.org"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := windowTitleFor(tt.mode, tt.url, tt.defURL, tt.onCard, tt.cm); got != tt.want {
				t.Fatalf("windowTitleFor = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMenuSnapshotLabels(t *testing.T) {
	t.Parallel()
	s := menuSnapshot{
		Mode:            modeWeb,
		WebURL:          "https://srv.example.com:8443",
		ExecutorEnabled: true,
		Paired:          true,
		ExecState:       execStateConnected,
		CanOpenBrowser:  true,
	}
	if got := s.webModeLabel(); got != "在线模式 (srv.example.com:8443)" {
		t.Fatalf("webModeLabel = %q", got)
	}
	if got := s.execToggleLabel(); got != "本机执行器（已连接）" {
		t.Fatalf("execToggleLabel = %q", got)
	}
	if got := s.execActionLabel(); got != "重新配对本机…" {
		t.Fatalf("execActionLabel = %q", got)
	}
	s.ExecState = execStateReconnecting
	if got := s.execToggleLabel(); got != "本机执行器（重连中…）" {
		t.Fatalf("execToggleLabel reconnecting = %q", got)
	}
	s.ExecutorEnabled = false
	if got := s.execToggleLabel(); got != "本机执行器（已暂停）" {
		t.Fatalf("execToggleLabel paused = %q", got)
	}
	s.Paired = false
	if got := s.execToggleLabel(); got != "启用本机执行器" {
		t.Fatalf("execToggleLabel unpaired = %q", got)
	}
	if got := s.execActionLabel(); got != "连接本机执行器…" {
		t.Fatalf("execActionLabel unpaired = %q", got)
	}
}

func TestProbeServerStatuses(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		status  int
		wantErr bool
	}{
		{http.StatusOK, false},
		{http.StatusUnauthorized, false},
		{http.StatusNotFound, false},
		{http.StatusBadGateway, true},
		{http.StatusServiceUnavailable, true},
		{http.StatusGatewayTimeout, true},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != "/api/capabilities" {
				t.Errorf("unexpected probe path %q", r.URL.Path)
			}
			w.WriteHeader(tc.status)
		}))
		err := probeServer(t.Context(), srv.URL)
		srv.Close()
		if (err != nil) != tc.wantErr {
			t.Errorf("status %d: err=%v wantErr=%v", tc.status, err, tc.wantErr)
		}
	}
}

func newTestController(t *testing.T, st *shellState, defURL string) (*controller, *windows) {
	t.Helper()
	dir := t.TempDir()
	if err := saveShellState(dir, st); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	w := &windows{
		ctx:      ctx,
		stop:     cancel,
		started:  make(chan struct{}),
		ended:    make(chan struct{}),
		stopped:  make(chan struct{}),
		postMain: func(func()) {},
	}
	c := newController(ctx, testConfig(dir), dir, defURL, st, procEnv, w, nil)
	c.probeFn = func(context.Context, string) error { return nil }
	c.confirmFn = func(_, _, _, _, _ string, onConfirm func()) { onConfirm() }
	return c, w
}

func TestControllerRuntimeModeSwitchingAndAutoPair(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"
	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	st := &shellState{
		Mode:            modeWeb,
		WebURL:          srvURL,
		ExecutorEnabled: true,
	}
	c, w := newTestController(t, st, srvURL)

	var (
		mu          sync.Mutex
		localBoots  int
		localDrains int
		wsStarts    int
		wsConnected = make(chan struct{}, 4)
		pairGate    = make(chan struct{})
	)
	c.bootLocal = func(ctx context.Context, onReady func(string, func() string, func(context.Context) (int, error))) (domain.StopReason, error) {
		mu.Lock()
		localBoots++
		mu.Unlock()
		onReady("http://127.0.0.1:22222", func() string { return "t1" }, func(context.Context) (int, error) { return 0, nil })
		<-ctx.Done()
		mu.Lock()
		localDrains++
		mu.Unlock()
		return domain.StopDrained, nil
	}
	c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		return &wsclient.StartedPair{
			Server: srvURL,
			Key:    privKey,
			Resp:   proto.PairStartResponse{PairID: "p1", VerifyURL: srvURL + "/pair?t=abc"},
			TTL:    time.Minute,
		}, nil
	}
	c.remote.waitPair = func(ctx context.Context, _ *http.Client, _ *wsclient.StartedPair) (proto.PairPollResponse, error) {
		select {
		case <-pairGate:
			return proto.PairPollResponse{Status: proto.PairConfirmed, MachineName: "Dev Mac"}, nil
		case <-ctx.Done():
			return proto.PairPollResponse{}, ctx.Err()
		}
	}
	c.remote.finalizePair = func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairFinalizeResponse, error) {
		return proto.PairFinalizeResponse{MachineID: "mach-42"}, nil
	}
	c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
		mu.Lock()
		wsStarts++
		mu.Unlock()
		if cfg.OnState != nil {
			cfg.OnState(wsclient.StateConnected, nil)
		}
		select {
		case wsConnected <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil
	}

	// 1. Entering ModeWeb unpaired for first time triggers auto-pair and opens VerifyURL.
	c.enterMode(modeWeb, srvURL, true)
	if got := w.pageURL(); got != srvURL+"/pair?t=abc" {
		t.Fatalf("auto-pair navURL = %q, want verify URL", got)
	}
	if !st.AutoPairPrompted[srvURL] {
		t.Fatal("AutoPairPrompted not marked true")
	}

	// 2. Completing pairing commits shell.json + key and starts wsclient immediately.
	close(pairGate)
	select {
	case <-wsConnected:
	case <-time.After(5 * time.Second):
		t.Fatal("remote executor did not start after pairing finalized")
	}
	snap := c.menuState()
	if !snap.Paired || snap.ExecState != execStateConnected || snap.Mode != modeWeb {
		t.Fatalf("menuState after pair = %+v, want paired connected web mode", snap)
	}

	// 3. Switch to Local mode stops remote executor and boots local server.
	c.requestSwitchMode(modeLocal)
	deadline := time.After(5 * time.Second)
	for {
		w.mu.Lock()
		base := w.base
		w.mu.Unlock()
		if base != "" {
			break
		}
		select {
		case <-deadline:
			t.Fatal("local server never became ready")
		default:
		}
	}
	if c.remote.status() != execStateStopped {
		t.Fatalf("remote status in local mode = %q, want stopped", c.remote.status())
	}

	// 4. Switch back to Web mode drains local server and restarts paired executor.
	c.requestSwitchMode(modeWeb)
	mu.Lock()
	drains := localDrains
	boots := localBoots
	mu.Unlock()
	if boots != 1 || drains != 1 {
		t.Fatalf("local boots=%d drains=%d, want 1 and 1", boots, drains)
	}
	select {
	case <-wsConnected:
	case <-time.After(5 * time.Second):
		t.Fatal("remote executor did not restart when switching back to web mode")
	}
	c.shutdown()
}

func TestControllerPauseKeepsPairingAndRevokedClearsPairing(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"
	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	st := &shellState{
		Mode:             modeWeb,
		WebURL:           srvURL,
		ExecutorEnabled:  true,
		AutoPairPrompted: map[string]bool{srvURL: true},
	}
	c, _ := newTestController(t, st, srvURL)
	if err := commitServerPairing(c.stateDir, st, srvURL, "mach-rev", "Mac", privKey); err != nil {
		t.Fatal(err)
	}

	revokeNow := make(chan struct{})
	started := make(chan struct{}, 2)
	c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
		if cfg.OnState != nil {
			cfg.OnState(wsclient.StateConnected, nil)
		}
		started <- struct{}{}
		select {
		case <-revokeNow:
			return wsclient.ErrRevoked
		case <-ctx.Done():
			return nil
		}
	}

	c.enterMode(modeWeb, srvURL, true)
	<-started

	// Pausing disables executor and stops wsclient, but keeps pairing intact.
	c.requestToggleExecutor()
	if st.ExecutorEnabled {
		t.Fatal("ExecutorEnabled = true after pause")
	}
	if _, ok := st.Pairings[srvURL]; !ok {
		t.Fatal("pausing executor must keep saved pairing intact")
	}
	if c.remote.status() != execStateStopped {
		t.Fatalf("status after pause = %q, want stopped", c.remote.status())
	}

	// Re-enabling resumes paired executor; revocation clears pairing.
	c.requestToggleExecutor()
	<-started
	close(revokeNow)

	deadline := time.After(5 * time.Second)
	for {
		c.mu.Lock()
		_, stillPaired := c.state.Pairings[srvURL]
		c.mu.Unlock()
		if !stillPaired {
			break
		}
		select {
		case <-deadline:
			t.Fatal("ErrRevoked did not clear server pairing")
		default:
		}
	}
	c.shutdown()
}

func TestControllerProbeErrorAndSetupCard(t *testing.T) {
	t.Parallel()
	st := &shellState{Mode: modeWeb, ExecutorEnabled: true}
	c, w := newTestController(t, st, "https://default.example.com")

	// Empty WebURL shows Setup card.
	c.enterMode(modeWeb, "", true)
	w.mu.Lock()
	if w.cardHTML == "" || c.curCardMode != cardModeSetup {
		w.mu.Unlock()
		t.Fatalf("expected setup card, got mode=%q htmlLen=%d", c.curCardMode, len(w.cardHTML))
	}
	w.mu.Unlock()

	// Unreachable server shows Error card.
	c.probeFn = func(context.Context, string) error { return errors.New("dial tcp: connection refused") }
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "connect", URL: "https://down.example.com"})
	w.mu.Lock()
	if w.cardHTML == "" || c.curCardMode != cardModeError {
		w.mu.Unlock()
		t.Fatalf("expected error card, got mode=%q", c.curCardMode)
	}
	w.mu.Unlock()

	// Cancel confirmation keeps current state.
	c.confirmFn = func(_, _, _, _, _ string, _ func()) {}
	c.requestSwitchMode(modeLocal)
	c.mu.Lock()
	mode := c.activeMode
	c.mu.Unlock()
	if mode != modeWeb {
		t.Fatalf("cancelled switch changed mode to %q", mode)
	}
}

func TestControllerConcurrentPairFinalizeAndShutdownNoDeadlock(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"
	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
	c, _ := newTestController(t, st, srvURL)

	finalizeEntered := make(chan struct{})
	releaseFinalize := make(chan struct{})
	c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		return &wsclient.StartedPair{
			Server: srvURL,
			Key:    privKey,
			Resp:   proto.PairStartResponse{PairID: "p-race", VerifyURL: srvURL + "/pair"},
			TTL:    time.Minute,
		}, nil
	}
	c.remote.waitPair = func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairPollResponse, error) {
		return proto.PairPollResponse{Status: proto.PairConfirmed, MachineName: "Race Mac"}, nil
	}
	c.remote.finalizePair = func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairFinalizeResponse, error) {
		close(finalizeEntered)
		<-releaseFinalize
		return proto.PairFinalizeResponse{MachineID: "mach-race"}, nil
	}
	c.remote.runClient = func(ctx context.Context, _ wsclient.Config) error {
		<-ctx.Done()
		return nil
	}

	c.enterMode(modeWeb, srvURL, true)
	<-finalizeEntered

	// Hold opMu via shutdown while finalize finishes and invokes handlePaired;
	// this must complete promptly without AB-BA deadlock.
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.shutdown()
	}()
	close(releaseFinalize)

	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("deadlock between pairing completion and controller shutdown")
	}
}

func TestControllerLocalOnReadyPreservesEditCard(t *testing.T) {
	t.Parallel()
	st := &shellState{Mode: modeLocal, WebURL: "https://mochy.example.com", ExecutorEnabled: true}
	c, w := newTestController(t, st, "https://mochy.example.com")

	bootEntered := make(chan struct{})
	releaseBoot := make(chan struct{})
	readyDone := make(chan struct{})
	c.bootLocal = func(ctx context.Context, onReady func(string, func() string, func(context.Context) (int, error))) (domain.StopReason, error) {
		close(bootEntered)
		<-releaseBoot
		onReady("http://127.0.0.1:23456", func() string { return "tok" }, func(context.Context) (int, error) { return 0, nil })
		close(readyDone)
		<-ctx.Done()
		return domain.StopDrained, nil
	}

	c.enterMode(modeLocal, "", true)
	<-bootEntered

	// Open edit server card before local boot finishes.
	c.openEditServerCard()
	close(releaseBoot)
	<-readyDone

	w.mu.Lock()
	cardHTML := w.cardHTML
	base := w.base
	w.mu.Unlock()
	if cardHTML == "" {
		t.Fatal("bootLocal onReady clobbered active edit card")
	}
	if base != "http://127.0.0.1:23456" {
		t.Fatalf("local base = %q, want http://127.0.0.1:23456", base)
	}

	// Cancelling the edit card returns cleanly to the local target.
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "cancel"})
	w.mu.Lock()
	cardAfter := w.cardHTML
	w.mu.Unlock()
	if cardAfter != "" {
		t.Fatal("cardHTML still set after cancelling edit card")
	}
	c.shutdown()
}
