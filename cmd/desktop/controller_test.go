//go:build darwin || linux || windows

package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wailsapp/wails/v3/pkg/application"

	"github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/machine/hostexec"
	"github.com/mochyai/mochy/internal/machine/proto"
	"github.com/mochyai/mochy/internal/machine/transport/wsclient"
	"github.com/mochyai/mochy/internal/testkit"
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
			if got := windowTitleForLocale(localeZhCN, tt.mode, tt.url, tt.defURL, tt.onCard, tt.cm); got != tt.want {
				t.Fatalf("windowTitleForLocale = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestMenuSnapshotLabels(t *testing.T) {
	t.Parallel()
	s := menuSnapshot{
		Locale:          localeZhCN,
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
	s.ExecState = execStateCLIActive
	if got := s.execToggleLabel(); got != "本机执行器（终端运行中）" {
		t.Fatalf("execToggleLabel cli_active = %q, want 本机执行器（终端运行中）", got)
	}
	if s.execActionEnabled() {
		t.Fatal("execAction must be disabled while ExecState is execStateCLIActive")
	}
	s.ExecState = execStateReconnecting
	if got := s.execToggleLabel(); got != "本机执行器（重连中…）" {
		t.Fatalf("execToggleLabel reconnecting = %q", got)
	}
	s.ExecState = execStateStopped
	if got := s.execToggleLabel(); got != "本机执行器（已断开）" {
		t.Fatalf("execToggleLabel stopped = %q, want 本机执行器（已断开）", got)
	}
	if !s.showExecToggle() {
		t.Fatal("paired web mode must show execToggle")
	}
	s.ExecutorEnabled = false
	if got := s.execToggleLabel(); got != "本机执行器（已暂停）" {
		t.Fatalf("execToggleLabel paused = %q", got)
	}
	s.Paired = false
	if s.showExecToggle() {
		t.Fatal("unpaired web mode must hide execToggle")
	}
	if !s.execActionEnabled() {
		t.Fatal("unpaired web mode with valid URL should enable execAction")
	}
	s.OnCard = true
	if s.execActionEnabled() {
		t.Fatal("execAction must be disabled while on any card")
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

func seedDesktopPairing(t *testing.T, stateDir, server, machineID, name string, key ed25519.PrivateKey) {
	t.Helper()
	if err := wsclient.CommitPairing(remoteServerDir(stateDir, server), &wsclient.StoredPairing{
		Server:    server,
		MachineID: machineID,
		Name:      name,
	}, key); err != nil {
		t.Fatal(err)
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
		locale:   localeZhCN,
		started:  make(chan struct{}),
		ended:    make(chan struct{}),
		stopped:  make(chan struct{}),
		postMain: func(func()) {},
	}
	c := newController(ctx, testConfig(dir), dir, "", defURL, st, procEnv, w, nil)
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
	c.remote.waitPair = func(ctx context.Context, _ *http.Client, _ *wsclient.StartedPair, _ <-chan struct{}) (proto.PairPollResponse, error) {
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

	// 1. Entering ModeWeb unpaired keeps pageURL() pinned to the validated server
	// origin and injects the session-ready probe instead of calling startPair
	// before an authenticated session is confirmed.
	c.enterMode(modeWeb, srvURL, true)
	if got := w.pageURL(); got != srvURL {
		t.Fatalf("pageURL() = %q, want %q", got, srvURL)
	}
	if st.AutoPairPrompted[srvURL] {
		t.Fatal("AutoPairPrompted must not be marked before pairing completes")
	}
	if scripts := w.navigationScripts(nil); len(scripts) != 2 || !strings.Contains(scripts[1], "mochy:session-ready") {
		t.Fatalf("pre-session navigationScripts = %v, want webBridge + session-ready probe", len(scripts))
	}
	c.handleSessionReady(srvURL)
	testkit.Eventually(t, "auto-confirm script available in navigationScripts", testkit.Patience, func() bool {
		scripts := w.navigationScripts(nil)
		return len(scripts) == 2 && strings.Contains(scripts[1], "/api/machines/pair/confirm")
	})

	// 2. Completing pairing commits shell.json + key, marks AutoPairPrompted,
	// and starts wsclient immediately.
	close(pairGate)
	select {
	case <-wsConnected:
	case <-time.After(5 * time.Second):
		t.Fatal("remote executor did not start after pairing finalized")
	}
	c.mu.Lock()
	prompted := st.AutoPairPrompted[srvURL]
	c.mu.Unlock()
	if !prompted {
		t.Fatal("AutoPairPrompted not marked true after pairing finalized")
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
	seedDesktopPairing(t, c.stateDir, srvURL, "mach-rev", "Mac", privKey)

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
	if !hasServerPairing(c.stateDir, c.cliDir, srvURL) {
		t.Fatal("pausing executor must keep saved pairing intact")
	}
	if c.remote.status() != execStateStopped {
		t.Fatalf("status after pause = %q, want stopped", c.remote.status())
	}

	// Re-enabling resumes paired executor; revocation clears pairing.
	c.requestToggleExecutor()
	<-started
	close(revokeNow)

	testkit.Eventually(t, "ErrRevoked cleared server pairing", testkit.Patience, func() bool {
		return !hasServerPairing(c.stateDir, c.cliDir, srvURL)
	})
	c.shutdown()
}

func TestControllerProbeErrorAndSetupCard(t *testing.T) {
	t.Parallel()
	st := &shellState{Mode: modeWeb, ExecutorEnabled: true}
	c, w := newTestController(t, st, "https://default.example.com")

	// Empty WebURL shows Setup card.
	c.enterMode(modeWeb, "", true)
	w.mu.Lock()
	if !w.card.active || c.curCard.mode != cardModeSetup {
		w.mu.Unlock()
		t.Fatalf("expected setup card, got mode=%q active=%v", c.curCard.mode, w.card.active)
	}
	w.mu.Unlock()

	// Unreachable server shows Error card.
	c.probeFn = func(context.Context, string) error { return errors.New("dial tcp: connection refused") }
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "connect", URL: "https://down.example.com"})
	w.mu.Lock()
	if !w.card.active || c.curCard.mode != cardModeError || w.webURL != "https://down.example.com" {
		w.mu.Unlock()
		t.Fatalf("expected error card for down.example.com, got mode=%q webURL=%q", c.curCard.mode, w.webURL)
	}
	w.mu.Unlock()

	// Opening Edit card from Error card, typing an invalid draft URL must NOT
	// overwrite w.webURL, and cancelling Edit card restores Error card.
	c.openEditServerCard()
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "connect", URL: "not-a-valid-url"})
	w.mu.Lock()
	if w.webURL != "https://down.example.com" || w.card.mode != cardModeEdit {
		w.mu.Unlock()
		t.Fatalf("invalid draft corrupted webURL=%q or card.mode=%q", w.webURL, w.card.mode)
	}
	w.mu.Unlock()
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "cancel"})
	w.mu.Lock()
	if !w.card.active || w.card.mode != cardModeError || w.webURL != "https://down.example.com" {
		w.mu.Unlock()
		t.Fatalf("cancelling edit card did not restore error card: card=%+v webURL=%q", w.card, w.webURL)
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
	c.remote.waitPair = func(context.Context, *http.Client, *wsclient.StartedPair, <-chan struct{}) (proto.PairPollResponse, error) {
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
	c.handleSessionReady(srvURL)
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

	// Simulate switching from ModeWeb to ModeLocal while opening edit card
	// before local boot finishes.
	w.mu.Lock()
	w.mode = modeWeb
	w.webReady = true
	w.webURL = "https://mochy.example.com"
	w.mu.Unlock()

	c.enterMode(modeLocal, "", true)
	<-bootEntered

	// Open edit server card before local boot finishes.
	c.openEditServerCard()
	close(releaseBoot)
	<-readyDone

	w.mu.Lock()
	cardActive := w.card.active
	base := w.base
	modeAfterReady := w.mode
	w.mu.Unlock()
	if !cardActive {
		t.Fatal("bootLocal onReady clobbered active edit card")
	}
	if base != "http://127.0.0.1:23456" || modeAfterReady != modeLocal {
		t.Fatalf("local base=%q mode=%q, want http://127.0.0.1:23456 and local", base, modeAfterReady)
	}

	// Clicking current mode (ModeLocal) while on edit card cancels the edit
	// card without interrupting/restarting the running local server, keeping modeLocal.
	c.requestSwitchMode(modeLocal)
	w.mu.Lock()
	cardAfter := w.card.active
	modeAfterCancel := w.mode
	w.mu.Unlock()
	if cardAfter || modeAfterCancel != modeLocal {
		t.Fatalf("after cancel: cardActive=%v mode=%q, want false and local", cardAfter, modeAfterCancel)
	}
	// Starting in ModeLocal still shows the saved WebURL host in menus.
	snap := c.menuState()
	if got := snap.webModeLabel(); got != "在线模式 (mochy.example.com)" {
		t.Fatalf("local mode menu webModeLabel = %q, want host from state.WebURL", got)
	}
	c.shutdown()
}

func TestControllerShutdownPropagatesLocalDrainError(t *testing.T) {
	t.Parallel()
	st := &shellState{Mode: modeLocal, ExecutorEnabled: true}
	c, _ := newTestController(t, st, "")

	wantErr := errors.New("retire failed")
	booted := make(chan struct{})
	c.bootLocal = func(ctx context.Context, onReady func(string, func() string, func(context.Context) (int, error))) (domain.StopReason, error) {
		onReady("http://127.0.0.1:23457", func() string { return "tok" }, func(context.Context) (int, error) { return 0, nil })
		close(booted)
		<-ctx.Done()
		return domain.StopDeadline, wantErr
	}

	c.enterMode(modeLocal, "", true)
	<-booted

	reason, err := c.shutdown()
	if reason != domain.StopDeadline || !errors.Is(err, wantErr) {
		t.Fatalf("shutdown() = (%q, %v), want (%q, %v)", reason, err, domain.StopDeadline, wantErr)
	}
}

func TestControllerRePairKeepsExistingExecutorUntilConfirmed(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"
	_, oldKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, newKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srvURL: true}}
	c, _ := newTestController(t, st, srvURL)
	seedDesktopPairing(t, c.stateDir, srvURL, "mach-old", "Old Mac", oldKey)

	oldStarted := make(chan struct{}, 1)
	oldStopped := make(chan struct{}, 1)
	newStarted := make(chan struct{}, 1)
	confirmGate := make(chan struct{})
	c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
		if cfg.OnState != nil {
			cfg.OnState(wsclient.StateConnected, nil)
		}
		if cfg.MachineID == "mach-old" {
			oldStarted <- struct{}{}
			<-ctx.Done()
			oldStopped <- struct{}{}
			return nil
		}
		newStarted <- struct{}{}
		<-ctx.Done()
		return nil
	}
	c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		return &wsclient.StartedPair{Server: srvURL, Key: newKey, Resp: proto.PairStartResponse{PairID: "p2", VerifyURL: srvURL + "/pair"}, TTL: time.Minute}, nil
	}
	c.remote.waitPair = func(ctx context.Context, _ *http.Client, _ *wsclient.StartedPair, _ <-chan struct{}) (proto.PairPollResponse, error) {
		select {
		case <-confirmGate:
			return proto.PairPollResponse{Status: proto.PairConfirmed, MachineName: "New Mac"}, nil
		case <-ctx.Done():
			return proto.PairPollResponse{}, ctx.Err()
		}
	}
	c.remote.finalizePair = func(context.Context, *http.Client, *wsclient.StartedPair) (proto.PairFinalizeResponse, error) {
		return proto.PairFinalizeResponse{MachineID: "mach-new"}, nil
	}

	c.enterMode(modeWeb, srvURL, true)
	<-oldStarted

	// Triggering re-pair must NOT stop the running old executor before confirmation.
	c.requestPairExecutor()
	select {
	case <-oldStopped:
		t.Fatal("old executor was stopped before re-pair was confirmed")
	default:
	}

	// Confirming replaces the old executor with the new one cleanly.
	close(confirmGate)
	select {
	case <-newStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("new executor did not start after re-pair confirmed")
	}
	c.shutdown()
}

func TestControllerOnlineQuitConfirmationWhenRemoteExecActive(t *testing.T) {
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
	c, w := newTestController(t, st, srvURL)
	seedDesktopPairing(t, c.stateDir, srvURL, "mach-quit", "Quit Mac", privKey)

	execReady := make(chan *hostexec.Executor, 1)
	worldDone := make(chan []byte, 1)
	c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
		var worldBuf []byte
		cfg.Exec.Attach(1, proto.Current, func(ch proto.Chunk) {
			if ch.ID == "call-world" {
				worldBuf = append(worldBuf, ch.Data...)
				if ch.End != nil {
					worldDone <- worldBuf
				}
			}
			go cfg.Exec.Ack(1, proto.Ack{ID: ch.ID, Seq: ch.Seq})
		})
		execReady <- cfg.Exec
		<-ctx.Done()
		return nil
	}
	c.enterMode(modeWeb, srvURL, true)

	var x *hostexec.Executor
	select {
	case x = <-execReady:
	case <-time.After(5 * time.Second):
		t.Fatal("remote executor did not start")
	}

	worldRoot := t.TempDir()
	worldReq, err := json.Marshal(hostexec.EnsureReq{Key: "w-quit", Root: worldRoot})
	if err != nil {
		t.Fatal(err)
	}
	x.Call(proto.Call{ID: "call-world", Kind: hostexec.OpWorldEnsure, Payload: worldReq, Epoch: 1, TimeoutMS: 10000})
	var worldReply struct {
		Result hostexec.EnsureRes `json:"result"`
	}
	select {
	case raw := <-worldDone:
		if err := json.Unmarshal(raw, &worldReply); err != nil {
			t.Fatalf("decode world reply: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("world.ensure did not finish")
	}

	gate := filepath.Join(worldRoot, "release")
	script := `while [ ! -f release ]; do sleep 0.05; done`
	if runtime.GOOS == "windows" {
		script = `powershell -NoProfile -Command "while (!(Test-Path release)) { Start-Sleep -Milliseconds 50 }"`
	}
	execPayload, err := json.Marshal(hostexec.ExecReq{
		World:  hostexec.World{Key: "w-quit", Inc: worldReply.Result.Inc},
		Script: script,
	})
	if err != nil {
		t.Fatal(err)
	}
	x.Call(proto.Call{ID: "call-run", Kind: hostexec.OpExecRun, Payload: execPayload, Epoch: 1, TimeoutMS: 20000})

	testkit.Eventually(t, "w.running() > 0 while remote command is active", testkit.Patience, func() bool {
		n, rerr := w.running()
		return rerr == nil && n > 0
	})

	// Quitting while remote command is active must prompt (asking=true) and NOT start drain.
	var promptPosted atomic.Bool
	w.postMain = func(func()) { promptPosted.Store(true) }
	w.requestQuit()
	testkit.Eventually(t, "quit confirmation dialog posted", testkit.Patience, func() bool {
		return w.asking.Load() && promptPosted.Load()
	})
	if w.ctx.Err() != nil {
		t.Fatal("requestQuit drained immediately despite active remote executor command")
	}

	// Cancel the dialog, let the command finish, and verify quit drains immediately when idle.
	w.asking.Store(false)
	if err := os.WriteFile(gate, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	testkit.Eventually(t, "w.running() == 0 after remote command finishes", testkit.Patience, func() bool {
		n, rerr := w.running()
		return rerr == nil && n == 0
	})
	w.requestQuit()
	testkit.Eventually(t, "requestQuit drains immediately once idle", testkit.Patience, func() bool {
		return w.ctx.Err() != nil
	})
	c.shutdown()
}

func TestResolveSharedCLIDir(t *testing.T) {
	t.Parallel()
	customState := filepath.Join(t.TempDir(), "custom-state")
	mochyHome := filepath.Join(t.TempDir(), "shared-mochy")

	// Custom state dir without MOCHY_HOME stays isolated.
	if got := resolveSharedCLIDir(customState, func(string) string { return "" }); got != "" {
		t.Fatalf("resolveSharedCLIDir(custom, empty) = %q, want empty", got)
	}
	// Explicit MOCHY_HOME always wins.
	got := resolveSharedCLIDir(customState, func(k string) string {
		if k == "MOCHY_HOME" {
			return mochyHome
		}
		return ""
	})
	if got != absOrClean(mochyHome) {
		t.Fatalf("resolveSharedCLIDir(MOCHY_HOME) = %q, want %q", got, absOrClean(mochyHome))
	}
}

func TestControllerCLIAdoptionAndSync(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"

	t.Run("CLI to Desktop adoption reuses MachineID without starting new pairing", func(t *testing.T) {
		t.Parallel()
		_, cliKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cliDir := filepath.Join(t.TempDir(), "mochy-cli")
		if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    srvURL,
			MachineID: "mach-cli-adopt",
			Name:      "CLI Mac",
		}, cliKey); err != nil {
			t.Fatal(err)
		}

		stateDir := t.TempDir()
		st, gotCLI, _, err := bootstrapShell(stateDir, testConfig(stateDir), func(k string) string {
			if k == "MOCHY_HOME" {
				return cliDir
			}
			return ""
		})
		if err != nil {
			t.Fatal(err)
		}
		if st.WebURL != srvURL {
			t.Fatalf("adopted WebURL = %q, want %q", st.WebURL, srvURL)
		}
		c, _ := newTestController(t, st, "")
		c.cliDir = gotCLI
		if !hasServerPairing(c.stateDir, cliDir, srvURL) {
			t.Fatal("expected hasServerPairing to see CLI pairing directly from cliDir")
		}

		c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
			t.Error("startPair must not be called when CLI pairing was adopted")
			return nil, errors.New("unexpected")
		}
		gotMachine := make(chan string, 1)
		c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
			gotMachine <- cfg.MachineID
			<-ctx.Done()
			return nil
		}

		c.enterMode(modeWeb, srvURL, true)
		select {
		case id := <-gotMachine:
			if id != "mach-cli-adopt" {
				t.Fatalf("runClient MachineID = %q, want mach-cli-adopt", id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("remote executor did not start with adopted CLI pairing")
		}
		c.shutdown()
	})

	t.Run("Desktop to CLI sync writes pairing to cliDir and leaves other-server CLI untouched", func(t *testing.T) {
		t.Parallel()
		_, deskKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cliDir := filepath.Join(t.TempDir(), "mochy-cli-sync")
		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
		c, _ := newTestController(t, st, srvURL)
		c.cliDir = cliDir
		c.remote.runClient = func(ctx context.Context, _ wsclient.Config) error {
			<-ctx.Done()
			return nil
		}

		c.handlePaired(srvURL, "mach-desk-1", "Desk Mac", deskKey)
		loaded, loadedKey, err := wsclient.LoadPairing(cliDir)
		if err != nil {
			t.Fatalf("LoadPairing(cliDir): %v", err)
		}
		if loaded.Server != srvURL || loaded.MachineID != "mach-desk-1" || !loadedKey.Equal(deskKey) {
			t.Fatalf("cliDir pairing mismatch: %+v", loaded)
		}

		// Pairing to a different server leaves cliDir untouched.
		_, otherKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		c.handlePaired("https://other.example.com", "mach-other", "Other", otherKey)
		still, _, err := wsclient.LoadPairing(cliDir)
		if err != nil {
			t.Fatalf("LoadPairing(cliDir) after other server: %v", err)
		}
		if still.Server != srvURL || still.MachineID != "mach-desk-1" {
			t.Fatalf("other server overwrote cliDir: %+v", still)
		}
		c.shutdown()
	})
}

func TestControllerCLILockHandoffAndRevocation(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"

	t.Run("yields with cli_active while CLI holds lock and auto-connects when released", func(t *testing.T) {
		t.Parallel()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cliDir := filepath.Join(t.TempDir(), "mochy-cli-lock")
		if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    srvURL,
			MachineID: "mach-lock-1",
			Name:      "Shared Mac",
		}, key); err != nil {
			t.Fatal(err)
		}

		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
		c, _ := newTestController(t, st, srvURL)
		c.cliDir = cliDir
		c.remote.lockRetryInterval = 20 * time.Millisecond

		var locked atomic.Bool
		locked.Store(true)
		c.remote.lockDir = func(dir string) (*os.File, error) {
			if locked.Load() {
				return nil, wsclient.ErrDirLocked
			}
			return wsclient.LockDir(dir)
		}
		connected := make(chan string, 1)
		c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
			if cfg.OnState != nil {
				cfg.OnState(wsclient.StateConnected, nil)
			}
			connected <- cfg.MachineID
			<-ctx.Done()
			return nil
		}

		c.enterMode(modeWeb, srvURL, true)
		testkit.Eventually(t, "execStateCLIActive while lock held", testkit.Patience, func() bool {
			snap := c.menuState()
			return snap.ExecState == execStateCLIActive && snap.execToggleLabel() == "本机执行器（终端运行中）"
		})

		// Release CLI lock; Desktop should acquire and connect automatically.
		locked.Store(false)
		select {
		case id := <-connected:
			if id != "mach-lock-1" {
				t.Fatalf("connected machine = %q, want mach-lock-1", id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Desktop did not take over after CLI lock released")
		}
		c.shutdown()
	})

	t.Run("lock release after CLI revocation clears Desktop pairing without connecting", func(t *testing.T) {
		t.Parallel()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cliDir := filepath.Join(t.TempDir(), "mochy-cli-rev")
		if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    srvURL,
			MachineID: "mach-lock-rev",
			Name:      "Revoked Mac",
		}, key); err != nil {
			t.Fatal(err)
		}

		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
		c, _ := newTestController(t, st, srvURL)
		c.cliDir = cliDir
		c.remote.lockRetryInterval = 20 * time.Millisecond

		var locked atomic.Bool
		locked.Store(true)
		c.remote.lockDir = func(dir string) (*os.File, error) {
			if locked.Load() {
				return nil, wsclient.ErrDirLocked
			}
			return wsclient.LockDir(dir)
		}
		c.remote.runClient = func(context.Context, wsclient.Config) error {
			t.Error("runClient must not be called after CLI cleared revoked pairing")
			return nil
		}

		c.enterMode(modeWeb, srvURL, true)
		testkit.Eventually(t, "execStateCLIActive before CLI revocation", testkit.Patience, func() bool {
			return c.remote.status() == execStateCLIActive
		})

		if err := wsclient.ClearPairing(cliDir, "mach-lock-rev"); err != nil {
			t.Fatal(err)
		}
		locked.Store(false)

		testkit.Eventually(t, "Desktop pairing cleared after CLI revocation", testkit.Patience, func() bool {
			c.mu.Lock()
			prompted := c.state.AutoPairPrompted[srvURL]
			c.mu.Unlock()
			return !hasServerPairing(c.stateDir, cliDir, srvURL) && prompted && c.remote.status() == execStateStopped
		})
		c.shutdown()
	})

	t.Run("CLI switching to another server persists Desktop isolated pairing", func(t *testing.T) {
		t.Parallel()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		_, otherKey, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cliDir := filepath.Join(t.TempDir(), "mochy-cli-switch")
		if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    srvURL,
			MachineID: "mach-orig",
			Name:      "Orig Mac",
		}, key); err != nil {
			t.Fatal(err)
		}

		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
		c, _ := newTestController(t, st, srvURL)
		c.cliDir = cliDir
		c.remote.lockRetryInterval = 20 * time.Millisecond

		var locked atomic.Bool
		locked.Store(true)
		c.remote.lockDir = func(dir string) (*os.File, error) {
			if locked.Load() {
				return nil, wsclient.ErrDirLocked
			}
			return wsclient.LockDir(dir)
		}
		connected := make(chan string, 1)
		c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
			if cfg.OnState != nil {
				cfg.OnState(wsclient.StateConnected, nil)
			}
			connected <- cfg.MachineID
			<-ctx.Done()
			return nil
		}

		c.enterMode(modeWeb, srvURL, true)
		testkit.Eventually(t, "execStateCLIActive before CLI server switch", testkit.Patience, func() bool {
			return c.remote.status() == execStateCLIActive
		})

		// CLI pairs to a different server, then releases lock.
		if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    "https://other.example.com",
			MachineID: "mach-other",
			Name:      "Other Mac",
		}, otherKey); err != nil {
			t.Fatal(err)
		}
		locked.Store(false)

		select {
		case id := <-connected:
			if id != "mach-orig" {
				t.Fatalf("connected machine = %q, want mach-orig", id)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Desktop did not reconnect after CLI switched server")
		}
		if !hasServerPairing(c.stateDir, cliDir, srvURL) {
			t.Fatal("isolated pairing was not persisted for srvURL after CLI switched server")
		}
		saved, savedKey, err := wsclient.LoadPairing(remoteServerDir(c.stateDir, srvURL))
		if err != nil || saved.MachineID != "mach-orig" || !savedKey.Equal(key) {
			t.Fatalf("isolated pairing = (%+v, err=%v), want mach-orig", saved, err)
		}
		c.shutdown()
	})
}

func TestControllerZeroClickAutoConfirmNudgeWakesPollImmediately(t *testing.T) {
	t.Parallel()
	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	var confirmed atomic.Bool
	firstPoll := make(chan struct{})
	var firstPollOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/machine/v1/pair/poll":
			firstPollOnce.Do(func() { close(firstPoll) })
			if confirmed.Load() {
				_ = json.NewEncoder(w).Encode(proto.PairPollResponse{Status: proto.PairConfirmed, MachineName: "Silent Mac"})
				return
			}
			_ = json.NewEncoder(w).Encode(proto.PairPollResponse{Status: proto.PairPending})
		case "/api/machine/v1/pair/finalize":
			_ = json.NewEncoder(w).Encode(proto.PairFinalizeResponse{MachineID: "mach-silent-1"})
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	st := &shellState{Mode: modeWeb, WebURL: srv.URL, ExecutorEnabled: true}
	c, w := newTestController(t, st, srv.URL)
	c.remote.pairPollInterval = 30 * time.Second // proves nudge wakes poll immediately without waiting 30s
	c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		return &wsclient.StartedPair{
			Server: srv.URL,
			Key:    privKey,
			Resp: proto.PairStartResponse{
				PairID:    "pair-fast",
				Code:      "ABCD-EFGH",
				VerifyURL: srv.URL + "/chat/settings/devices?pair=tok-fast",
			},
			TTL: time.Minute,
		}, nil
	}
	connected := make(chan string, 1)
	c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
		connected <- cfg.MachineID
		<-ctx.Done()
		return nil
	}

	c.enterMode(modeWeb, srv.URL, true)
	if got := w.pageURL(); got != srv.URL {
		t.Fatalf("pageURL() = %q, want %q", got, srv.URL)
	}
	readyMsg, err := json.Marshal(bridgeMessage{Type: bridgeMsgSessionReady})
	if err != nil {
		t.Fatal(err)
	}
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, srv.URL, nil, nil, string(readyMsg), &application.OriginInfo{Origin: "https://evil.example", IsMainFrame: true}, nil, c.handleSessionReady) {
		t.Fatal("cross-origin mochy:session-ready must be rejected")
	}
	if handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, srv.URL, nil, nil, string(readyMsg), &application.OriginInfo{Origin: srv.URL, IsMainFrame: false}, nil, c.handleSessionReady) {
		t.Fatal("subframe mochy:session-ready must be rejected")
	}
	if !handleWebBridgeMessageForOS(t.Context(), "darwin", modeWeb, srv.URL, nil, nil, string(readyMsg), &application.OriginInfo{Origin: srv.URL, IsMainFrame: true}, nil, c.handleSessionReady) {
		t.Fatal("same-origin main-frame mochy:session-ready was rejected")
	}
	testkit.Eventually(t, "auto-confirm script with token ready", testkit.Patience, func() bool {
		scripts := w.navigationScripts(nil)
		return len(scripts) == 2 && strings.Contains(scripts[1], `"token":"tok-fast"`)
	})

	// Wait for the initial pending poll, then flip to confirmed and send the
	// mochy:pair-confirmed bridge message to wake polling immediately.
	<-firstPoll
	confirmed.Store(true)
	msg, err := json.Marshal(bridgeMessage{Type: bridgeMsgPairConfirmed, ID: "pair-fast"})
	if err != nil {
		t.Fatal(err)
	}
	ok := handleWebBridgeMessageForOS(
		t.Context(), "darwin", modeWeb, srv.URL, nil, nil, string(msg),
		&application.OriginInfo{Origin: srv.URL, IsMainFrame: true},
		c.handlePairConfirmed, nil,
	)
	if !ok {
		t.Fatal("mochy:pair-confirmed bridge message was not accepted")
	}

	select {
	case id := <-connected:
		if id != "mach-silent-1" {
			t.Fatalf("connected machine = %q, want mach-silent-1", id)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("nudge did not wake pairing poll immediately")
	}
	c.shutdown()
}

func TestControllerPreLoginQuitDoesNotMarkPromptedAndRevokePreventsAutoRePair(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"
	_, privKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Pre-login quit leaves AutoPairPrompted false in shell.json.
	st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
	c, _ := newTestController(t, st, srvURL)
	c.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		return &wsclient.StartedPair{Server: srvURL, Key: privKey, Resp: proto.PairStartResponse{PairID: "p-pre", Code: "AAAA-BBBB"}, TTL: time.Minute}, nil
	}
	c.remote.waitPair = func(ctx context.Context, _ *http.Client, _ *wsclient.StartedPair, _ <-chan struct{}) (proto.PairPollResponse, error) {
		<-ctx.Done()
		return proto.PairPollResponse{}, ctx.Err()
	}

	c.enterMode(modeWeb, srvURL, true)
	c.handleSessionReady(srvURL)
	c.shutdown()

	reloaded, err := loadOrInitShellState(c.stateDir, srvURL)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.AutoPairPrompted[srvURL] {
		t.Fatal("quitting before login/confirmation must not mark AutoPairPrompted")
	}

	// 2. Revoking a paired machine sets AutoPairPrompted=true and prevents auto-re-pair.
	st2 := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
	c2, _ := newTestController(t, st2, srvURL)
	seedDesktopPairing(t, c2.stateDir, srvURL, "mach-rev2", "Rev2", privKey)
	c2.remote.runClient = func(context.Context, wsclient.Config) error {
		return wsclient.ErrRevoked
	}
	c2.enterMode(modeWeb, srvURL, true)
	testkit.Eventually(t, "revoked pairing cleared and AutoPairPrompted set", testkit.Patience, func() bool {
		c2.mu.Lock()
		prompted := c2.state.AutoPairPrompted[srvURL]
		c2.mu.Unlock()
		return !hasServerPairing(c2.stateDir, c2.cliDir, srvURL) && prompted
	})

	c2.remote.startPair = func(context.Context, *http.Client, string, string) (*wsclient.StartedPair, error) {
		t.Error("auto-pair must not restart after explicit revocation")
		return nil, errors.New("unexpected")
	}
	c2.enterMode(modeWeb, srvURL, true)
	c2.handleSessionReady(srvURL)
	c2.shutdown()
}

func TestControllerBidirectionalYieldIdleBusyTakeoverAndAutoReturn(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"

	t.Run("idle Desktop yields to CLI and automatically reconnects when CLI exits", func(t *testing.T) {
		t.Parallel()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cliDir := filepath.Join(t.TempDir(), "mochy-yield-idle")
		if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    srvURL,
			MachineID: "mach-yield-idle",
			Name:      "Idle Mac",
		}, key); err != nil {
			t.Fatal(err)
		}

		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
		c, _ := newTestController(t, st, srvURL)
		c.cliDir = cliDir
		c.remote.lockRetryInterval = 20 * time.Millisecond

		connected := make(chan int, 4)
		var sessionNum atomic.Int32
		c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
			n := int(sessionNum.Add(1))
			if cfg.OnState != nil {
				cfg.OnState(wsclient.StateConnected, nil)
			}
			connected <- n
			<-ctx.Done()
			return nil
		}

		c.enterMode(modeWeb, srvURL, true)
		select {
		case n := <-connected:
			if n != 1 {
				t.Fatalf("first session = %d, want 1", n)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Desktop did not connect initially")
		}

		// CLI requests lock via AcquireDirLock: idle Desktop must yield.
		var cliLock *os.File
		testkit.Eventually(t, "CLI AcquireDirLock yields idle Desktop", testkit.Patience, func() bool {
			f, aerr := wsclient.AcquireDirLock(t.Context(), cliDir, false)
			if aerr == nil {
				cliLock = f
				return true
			}
			return false
		})
		defer cliLock.Close()

		testkit.Eventually(t, "Desktop enters execStateCLIActive after yielding", testkit.Patience, func() bool {
			snap := c.menuState()
			return snap.ExecState == execStateCLIActive && snap.execToggleLabel() == "本机执行器（终端运行中）"
		})

		// CLI exits and releases lock: Desktop must automatically retake lock and reconnect.
		if err := cliLock.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case n := <-connected:
			if n != 2 {
				t.Fatalf("second session = %d, want 2", n)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("Desktop did not automatically reconnect after CLI released lock")
		}
		testkit.Eventually(t, "Desktop returns to execStateConnected", testkit.Patience, func() bool {
			return c.remote.status() == execStateConnected
		})
		c.shutdown()
	})

	t.Run("busy Desktop refuses without takeover and yields with takeover then auto-returns", func(t *testing.T) {
		t.Parallel()
		_, key, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		cliDir := filepath.Join(t.TempDir(), "mochy-yield-busy")
		if err := wsclient.CommitPairing(cliDir, &wsclient.StoredPairing{
			Server:    srvURL,
			MachineID: "mach-yield-busy",
			Name:      "Busy Mac",
		}, key); err != nil {
			t.Fatal(err)
		}

		st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true}
		c, w := newTestController(t, st, srvURL)
		c.cliDir = cliDir
		c.remote.lockRetryInterval = 20 * time.Millisecond

		execReady := make(chan *hostexec.Executor, 4)
		worldDone := make(chan []byte, 1)
		var sessionNum atomic.Int32
		c.remote.runClient = func(ctx context.Context, cfg wsclient.Config) error {
			n := sessionNum.Add(1)
			if n == 1 {
				var worldBuf []byte
				cfg.Exec.Attach(1, proto.Current, func(ch proto.Chunk) {
					if ch.ID == "call-world-yield" {
						worldBuf = append(worldBuf, ch.Data...)
						if ch.End != nil {
							worldDone <- worldBuf
						}
					}
					go cfg.Exec.Ack(1, proto.Ack{ID: ch.ID, Seq: ch.Seq})
				})
			}
			if cfg.OnState != nil {
				cfg.OnState(wsclient.StateConnected, nil)
			}
			execReady <- cfg.Exec
			<-ctx.Done()
			return nil
		}

		c.enterMode(modeWeb, srvURL, true)
		var x *hostexec.Executor
		select {
		case x = <-execReady:
		case <-time.After(5 * time.Second):
			t.Fatal("Desktop did not connect initially")
		}

		// Start a blocking remote command so Desktop is busy (active() == 1).
		worldRoot := t.TempDir()
		worldReq, err := json.Marshal(hostexec.EnsureReq{Key: "w-yield", Root: worldRoot})
		if err != nil {
			t.Fatal(err)
		}
		x.Call(proto.Call{ID: "call-world-yield", Kind: hostexec.OpWorldEnsure, Payload: worldReq, Epoch: 1, TimeoutMS: 10000})
		var worldReply struct {
			Result hostexec.EnsureRes `json:"result"`
		}
		select {
		case raw := <-worldDone:
			if err := json.Unmarshal(raw, &worldReply); err != nil {
				t.Fatalf("decode world reply: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("world.ensure did not finish")
		}
		script := `while [ ! -f release ]; do sleep 0.05; done`
		if runtime.GOOS == "windows" {
			script = `powershell -NoProfile -Command "while (!(Test-Path release)) { Start-Sleep -Milliseconds 50 }"`
		}
		execPayload, err := json.Marshal(hostexec.ExecReq{
			World:  hostexec.World{Key: "w-yield", Inc: worldReply.Result.Inc},
			Script: script,
		})
		if err != nil {
			t.Fatal(err)
		}
		x.Call(proto.Call{ID: "call-run-yield", Kind: hostexec.OpExecRun, Payload: execPayload, Epoch: 1, TimeoutMS: 20000})

		testkit.Eventually(t, "Desktop remote executor active > 0", testkit.Patience, func() bool {
			n, rerr := w.running()
			return rerr == nil && n > 0
		})

		// CLI without --takeover must get *wsclient.DesktopBusyError and Desktop stays connected.
		var busyErr *wsclient.DesktopBusyError
		testkit.Eventually(t, "busy Desktop refuses CLI without takeover", testkit.Patience, func() bool {
			_, aerr := wsclient.AcquireDirLock(t.Context(), cliDir, false)
			return errors.As(aerr, &busyErr)
		})
		if busyErr.Active != 1 {
			t.Fatalf("busyErr.Active = %d, want 1", busyErr.Active)
		}
		if c.remote.status() != execStateConnected {
			t.Fatalf("Desktop status after busy refusal = %q, want connected", c.remote.status())
		}

		// CLI with --takeover interrupts Desktop and acquires the lock.
		cliLock, err := wsclient.AcquireDirLock(t.Context(), cliDir, true)
		if err != nil {
			t.Fatalf("AcquireDirLock(takeover=true): %v", err)
		}
		defer cliLock.Close()
		testkit.Eventually(t, "Desktop yields to CLI on takeover", testkit.Patience, func() bool {
			return c.remote.status() == execStateCLIActive
		})

		// Releasing CLI lock lets Desktop automatically reconnect.
		if err := cliLock.Close(); err != nil {
			t.Fatal(err)
		}
		select {
		case <-execReady:
		case <-time.After(5 * time.Second):
			t.Fatal("Desktop did not auto-return after takeover CLI exited")
		}
		c.shutdown()
	})
}

func TestLaunchWindowCloseSuppressionAndCardLocaleDraftPreservation(t *testing.T) {
	t.Parallel()
	const srvURL = "https://mochy.example.com"
	st := &shellState{Mode: modeWeb, WebURL: srvURL, ExecutorEnabled: true, AutoPairPrompted: map[string]bool{srvURL: true}}
	c, w := newTestController(t, st, srvURL)

	probeStarted := make(chan struct{})
	releaseProbe := make(chan struct{})
	c.probeFn = func(ctx context.Context, _ string) error {
		close(probeStarted)
		select {
		case <-releaseProbe:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	enterDone := make(chan struct{})
	go func() {
		defer close(enterDone)
		c.enterMode(modeWeb, srvURL, true)
	}()

	<-probeStarted
	win := &fakeAppWindow{id: 50}
	w.handleWindowClosing(win, true, 1, func() {}, func() {})
	w.mu.Lock()
	dismissed := w.launchDismissed
	w.mu.Unlock()
	if !dismissed {
		t.Fatal("closing the only launch window during probe must mark launchDismissed")
	}
	close(releaseProbe)
	<-enterDone
	w.mu.Lock()
	stillDismissed := w.launchDismissed
	w.mu.Unlock()
	if stillDismissed {
		t.Fatal("enterWebLocked must consume launchDismissed after probe completes")
	}

	// Switching card language while editing preserves typed draft (including empty string).
	c.openEditServerCard()
	typed := "https://custom.example.org"
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "set-locale", Locale: "en", Draft: &typed})
	w.mu.Lock()
	htmlAfterTyped := w.card.html
	w.mu.Unlock()
	if !strings.Contains(htmlAfterTyped, `value="https://custom.example.org"`) {
		t.Fatalf("set-locale did not preserve typed draft URL: %s", htmlAfterTyped)
	}
	empty := ""
	c.handleCardAction(cardAction{Type: cardActionMessageType, Action: "set-locale", Locale: "zh-CN", Draft: &empty})
	w.mu.Lock()
	htmlAfterEmpty := w.card.html
	w.mu.Unlock()
	if !strings.Contains(htmlAfterEmpty, `value=""`) {
		t.Fatalf("set-locale did not preserve cleared empty draft URL: %s", htmlAfterEmpty)
	}
	c.shutdown()
}
