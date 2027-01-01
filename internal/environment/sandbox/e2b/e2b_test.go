//go:build darwin || linux

package e2b_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/environment/sandbox/e2b"
	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/execenv/execenvtest"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/contract"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type testClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *testClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

func (c *testClock) NewTimer(d time.Duration) kernel.Timer { return realTimer{t: time.NewTimer(d)} }

type realTimer struct{ t *time.Timer }

func (r realTimer) C() <-chan time.Time { return r.t.C }
func (r realTimer) Stop() bool          { return r.t.Stop() }

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func newTestProvider(t *testing.T, srv *mockE2BServer, mut func(*e2b.Config)) *e2b.Provider {
	t.Helper()
	cfg := e2b.Config{
		APIKey:     kernel.NewSecret(mockAPIKey),
		APIURL:     srv.ctrlSrv.URL,
		SandboxURL: srv.envdSrv.URL,
		HelperDir:  ensureTestHelperDir(t),
	}
	if mut != nil {
		mut(&cfg)
	}
	p, err := e2b.New(cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Close() })
	return p
}

func newSubject(t *testing.T, srv *mockE2BServer) execenvtest.Subject {
	t.Helper()
	owner := kernel.OwnerID("o-" + randHex(6))
	peer := func() execenv.Provisioner { return newTestProvider(t, srv, nil) }
	return execenvtest.Subject{
		Driver:   newTestProvider(t, srv, nil).Driver(),
		NewPeer:  peer,
		Crashing: func() execenv.Provisioner { return crashingProvider{newTestProvider(t, srv, nil)} },
		NewWorld: func(label execenv.Label) (execenv.WorldKey, execenv.Spec) {
			return execenv.WorldKey("w-" + randHex(8)), execenv.Spec{Owner: owner, Label: label}
		},
		Stranger:        "stranger",
		RestartWorld:    func(_ context.Context, ref execenv.Ref) error { return srv.restartSandbox(ref.Handle) },
		MakeUnreachable: func(execenv.Ref) { srv.down.Store(true) },
		Restore:         func(execenv.Ref) { srv.down.Store(false) },
		NotApplicable: contract.NotApplicable{
			"MoveHolder": "every server pod reaches E2B control plane and envd directly; no process holds a sandbox",
			"Revoke":     "an E2B sandbox has no machine pairing to revoke",
			"HostEnv":    "an E2B sandbox has its microVM environment, not the server process's",
			"LoginShell": "scripts run in a plain shell -c inside the microVM",
		},
	}
}

type crashingProvider struct{ *e2b.Provider }

func (c crashingProvider) Open(ctx context.Context, ref execenv.Ref) (execenv.World, error) {
	w, err := c.Provider.Open(ctx, ref)
	if err != nil {
		return nil, err
	}
	return crashWorld{w}, nil
}

type crashWorld struct{ execenv.World }

func (w crashWorld) Process() execenv.Process { return crashProc{w.World.Process()} }

type crashProc struct{ execenv.Process }

var errCrashed = errors.New("crashed after start")

func (p crashProc) Start(ctx context.Context, key execenv.StartKey, c execenv.Cmd) error {
	if err := p.Process.Start(ctx, key, c); err != nil {
		return err
	}
	return errCrashed
}

func TestContract(t *testing.T) {
	t.Parallel()
	execenvtest.Run(t, func(t *testing.T) execenvtest.Subject {
		srv := newMockE2BServer(t)
		return newSubject(t, srv)
	})
}

func TestOptionalCapabilities_SuspenderAndDialer(t *testing.T) {
	t.Parallel()
	execenvtest.TestSuspender(t, func(t *testing.T) execenvtest.Subject {
		return newSubject(t, newMockE2BServer(t))
	})
	execenvtest.TestDialer(t, func(t *testing.T) execenvtest.Subject {
		return newSubject(t, newMockE2BServer(t))
	})
}

func TestE2B_ProtocolPaginationColdResume502AndIsolation(t *testing.T) {
	t.Parallel()
	clk := &testClock{now: time.Unix(1_700_000_000, 0)}
	srv := newMockE2BServer(t)
	srv.nowFn = clk.Now
	srv.pageSize = 1 // force multi-page X-Next-Token pagination!
	p := newTestProvider(t, srv, func(c *e2b.Config) {
		c.Clock = clk
		c.Resizable = true
		c.TimeoutSeconds = 600
	})
	ctx := t.Context()

	// 1. DaemonStatus reports StrongIsolation=true (Firecracker) with default denyOut.
	ds, err := p.DaemonStatus(ctx)
	if err != nil || !ds.IsolationVerified || !ds.StrongIsolation || ds.ActiveRuntime != "firecracker" || !strings.HasPrefix(ds.ID, "e2b:") {
		t.Fatalf("DaemonStatus = %+v, %v", ds, err)
	}

	// Fail-closed DaemonStatus when allowPublicTraffic=true or denyOut misses private CIDRs.
	pBadPub := newTestProvider(t, srv, func(c *e2b.Config) { c.AllowPublicTraffic = true })
	if st, err := pBadPub.DaemonStatus(ctx); err != nil || st.IsolationVerified || st.StrongIsolation {
		t.Fatalf("allowPublicTraffic DaemonStatus = %+v, %v", st, err)
	}
	pBadDeny := newTestProvider(t, srv, func(c *e2b.Config) { c.DenyOut = "10.0.0.0/8" })
	if st, err := pBadDeny.DaemonStatus(ctx); err != nil || st.IsolationVerified || st.StrongIsolation {
		t.Fatalf("incomplete denyOut DaemonStatus = %+v, %v", st, err)
	}

	// 2. Create two worlds and verify X-Next-Token pagination + snake_case allow_internet_access + allowPublicTraffic=false.
	ref1, err := p.Ensure(ctx, "k-1", execenv.Spec{Owner: "alice", Label: "lbl", ContainerName: "mochy-idem-1", Profile: e2b.ProfileHeavy})
	if err != nil {
		t.Fatal(err)
	}
	ref2, err := p.Ensure(ctx, "k-2", execenv.Spec{Owner: "alice", Label: "lbl", NetworkMode: "none"})
	if err != nil {
		t.Fatal(err)
	}
	listed, err := p.List(ctx, "lbl")
	if err != nil || len(listed) != 2 {
		t.Fatalf("paginated List = %v, %v; want 2", listed, err)
	}
	owned, err := p.Owned(ctx, "alice")
	if err != nil || len(owned) != 2 {
		t.Fatalf("Owned = %+v, %v", owned, err)
	}
	desc, err := p.Describe(ctx, execenv.Ref{Provider: e2b.ProviderID, Handle: ref1.Handle[:8]})
	if err != nil || desc.Ref != ref1 || desc.Runtime != "firecracker" {
		t.Fatalf("Describe prefix = %+v, %v", desc, err)
	}

	srv.mu.Lock()
	if len(srv.createReqs) < 2 {
		srv.mu.Unlock()
		t.Fatalf("expected 2 createReqs, got %d", len(srv.createReqs))
	}
	// Verify snake_case allow_internet_access on both requests.
	if v, ok := srv.createReqs[0]["allow_internet_access"].(bool); !ok || !v {
		t.Fatalf("createReq[0] allow_internet_access = %v", srv.createReqs[0]["allow_internet_access"])
	}
	if v, ok := srv.createReqs[1]["allow_internet_access"].(bool); !ok || v {
		t.Fatalf("createReq[1] (NetworkMode=none) allow_internet_access = %v, want false", srv.createReqs[1]["allow_internet_access"])
	}
	srv.mu.Unlock()

	// 3. Pause + 409 sandbox_snapshot_guest_agent_unresponsive automatic memory:false cold-boot fallback!
	if err := p.Stop(ctx, ref1, time.Second); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	// DeferRelease on paused sandbox must NOT wake it.
	if err := p.DeferRelease(ctx, ref1, "deferred-key"); err != nil {
		t.Fatalf("DeferRelease: %v", err)
	}
	if st, err := p.Inspect(ctx, ref1); err != nil || st.Alive {
		t.Fatalf("paused Inspect = %+v, %v", st, err)
	}
	srv.mu.Lock()
	srv.unresponsiveOnce[ref1.Handle] = true
	srv.mu.Unlock()
	resumed, err := p.Ensure(ctx, "k-1", execenv.Spec{Owner: "alice", Label: "lbl"})
	if err != nil || resumed != ref1 {
		t.Fatalf("cold-boot fallback Ensure = %v, %v", resumed, err)
	}
	srv.mu.Lock()
	if len(srv.connectReqs) < 2 || srv.connectReqs[0]["memory"] != true || srv.connectReqs[1]["memory"] != false {
		srv.mu.Unlock()
		t.Fatalf("connectReqs = %+v, want memory:true then memory:false fallback", srv.connectReqs)
	}
	srv.mu.Unlock()

	// 4. Gzip-compressed Connect-RPC streaming events + Browser + Searcher + Trees.
	srv.gzipEvents.Store(true)
	w, err := p.Open(ctx, ref1)
	if err != nil {
		t.Fatal(err)
	}
	tg, err := w.FS().Resolve(ctx, "src/hello.go")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.FS().Write(ctx, tg, []byte("package main\nfunc Greeting() {}\n"), execenv.CreateIfAbsent()); err != nil {
		t.Fatalf("Write: %v", err)
	}
	d := p.Driver()
	if d.Provisioner == nil || d.Inventory == nil || d.Suspender == nil || d.Dialer == nil || d.DaemonInfo == nil || d.Deferrer == nil {
		t.Fatalf("e2b Driver() missing expected capability: %+v", d)
	}
	if d.VolumeCleaner != nil {
		t.Fatalf("e2b Driver() unexpectedly exposes VolumeCleaner: %+v", d)
	}
	ext, err := w.FS().Extensions(ctx)
	if err != nil {
		t.Fatalf("FS.Extensions: %v", err)
	}
	if ext.Searcher == nil || ext.Renamer == nil || ext.Archiver == nil || ext.Extractor == nil || ext.BatchReader != nil {
		t.Fatalf("e2b FS.Extensions = %+v", ext)
	}
	grepRes, err := ext.Searcher.Grep(ctx, execenv.GrepQuery{
		Pattern:     "Greeting",
		Mode:        execenv.GrepContent,
		LineNumbers: true,
	})
	if err != nil || !strings.Contains(grepRes.Output, "src/hello.go:2:func Greeting() {}") {
		t.Fatalf("Grep = %+v, %v", grepRes, err)
	}
	br, err := w.Browser(ctx)
	if err != nil || br == nil {
		t.Fatalf("Browser = %v, %v", br, err)
	}
	if _, _, err := br.ListFiles(ctx, "/proc", 10); !errors.Is(err, execenv.ErrPathRefused) {
		t.Fatalf("ListFiles(/proc) = %v, want ErrPathRefused", err)
	}
	srcDir, _ := w.FS().Resolve(ctx, "src")
	entries, more, err := br.ListFiles(ctx, srcDir.Path, 10)
	if err != nil || more || len(entries) != 1 || entries[0].Name != "hello.go" {
		t.Fatalf("ListFiles(src) = %+v, %v, %v", entries, more, err)
	}
	bf, err := br.OpenFile(ctx, filepath.Join(srcDir.Path, "hello.go"))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(bf)
	_ = bf.Close()
	if !strings.Contains(string(body), "Greeting") {
		t.Fatalf("OpenFile body = %q", body)
	}

	// Archive + Extract + Walk.
	arc, err := ext.Archiver.Archive(ctx, srcDir)
	if err != nil {
		t.Fatalf("Archive: %v", err)
	}
	arcBytes, err := io.ReadAll(arc)
	_ = arc.Close()
	if err != nil {
		t.Fatal(err)
	}
	tr := tar.NewReader(bytes.NewReader(arcBytes))
	if hdr, err := tr.Next(); err != nil || !strings.Contains(hdr.Name, "src") {
		t.Fatalf("Archive tar first entry = %+v, %v", hdr, err)
	}
	dstDir, _ := w.FS().Resolve(ctx, "extracted")
	if err := ext.Extractor.Extract(ctx, dstDir, bytes.NewReader(arcBytes)); err != nil {
		t.Fatalf("Extract: %v", err)
	}
	walked, err := w.FS().Walk(ctx, dstDir, execenv.WalkSpec{HashUpTo: 1 << 20})
	if err != nil || len(walked.Entries) != 1 || !strings.HasSuffix(walked.Entries[0].Rel, "hello.go") || len(walked.Entries[0].SHA256) != 32 {
		t.Fatalf("Walk = %+v, %v", walked, err)
	}

	// 5. Throttled TTL refresh triggers POST /sandboxes/{id}/timeout once remaining < Timeout/3.
	clk.Advance(450 * time.Second)
	if _, err := w.FS().Stat(ctx, tg); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	tc := srv.timeoutCalls
	srv.mu.Unlock()
	if tc == 0 {
		t.Fatal("expected throttled TTL refresh POST /sandboxes/{id}/timeout")
	}

	// 6. Proxy plain-text 502 disambiguation -> ErrUnavailable when paused, ErrNotFound when deleted.
	srv.force502.Store(true)
	if _, err := w.FS().Stat(ctx, tg); !errors.Is(err, execenv.ErrUnavailable) {
		t.Fatalf("502 on running sandbox = %v, want ErrUnavailable", err)
	}
	srv.force502.Store(false)
	if err := p.Destroy(ctx, ref2); err != nil {
		t.Fatal(err)
	}
	srv.force502.Store(true)
	if _, err := p.Open(ctx, ref2); !errors.Is(err, execenv.ErrNotFound) {
		t.Fatalf("Open destroyed ref2 = %v, want ErrNotFound", err)
	}
}

func TestE2B_ReviewFixes_RetentionAllowOutTokenKeepAliveTTYAndDial(t *testing.T) {
	t.Parallel()
	clk := &testClock{now: time.Unix(1_700_000_000, 0)}
	srv := newMockE2BServer(t)
	srv.nowFn = clk.Now
	ctx := t.Context()

	// 1. AllowOut overlapping mandatory or configured DenyOut fails DaemonStatus closed;
	// non-overlapping AllowOut succeeds and reports UsesNamedVolumes=false.
	for _, badAllow := range []string{"10.0.0.0/24", "169.254.169.254/32", "198.51.100.0/24"} {
		pBad := newTestProvider(t, srv, func(c *e2b.Config) {
			c.DenyOut = e2b.DefaultDenyOut + ",198.51.100.0/24"
			c.AllowOut = badAllow
		})
		st, err := pBad.DaemonStatus(ctx)
		if err != nil || st.IsolationVerified || st.StrongIsolation || st.UsesNamedVolumes {
			t.Fatalf("AllowOut=%q DaemonStatus = %+v, %v; want unverified and UsesNamedVolumes=false", badAllow, st, err)
		}
	}

	p := newTestProvider(t, srv, func(c *e2b.Config) {
		c.Clock = clk
		c.TimeoutSeconds = 600
		c.PausedRetentionSeconds = 7200
		c.AllowOut = "1.1.1.1/32"
		c.MaxOutputBytes = 1024
	})
	ds, err := p.DaemonStatus(ctx)
	if err != nil || !ds.IsolationVerified || !ds.StrongIsolation || ds.UsesNamedVolumes {
		t.Fatalf("DaemonStatus(valid AllowOut) = %+v, %v", ds, err)
	}

	// 2. Persistent world omits pausedRetentionSeconds while ephemeral sends it;
	// secure=true is sent; offline NetworkMode="none" clears network.allowOut.
	refPersist, err := p.Ensure(ctx, "k-persist", execenv.Spec{Owner: "alice", Label: "l1", Persistent: true})
	if err != nil {
		t.Fatalf("Ensure persistent: %v", err)
	}
	if _, err := p.Ensure(ctx, "k-ephem", execenv.Spec{Owner: "alice", Label: "l1", Persistent: false, NetworkMode: "none"}); err != nil {
		t.Fatalf("Ensure ephemeral offline: %v", err)
	}
	srv.mu.Lock()
	reqPersist := srv.createReqs[0]
	reqEphem := srv.createReqs[1]
	srv.mu.Unlock()
	if _, has := reqPersist["pausedRetentionSeconds"]; has {
		t.Fatalf("persistent world must omit pausedRetentionSeconds, got %v", reqPersist["pausedRetentionSeconds"])
	}
	if v, ok := reqPersist["secure"].(bool); !ok || !v {
		t.Fatalf("secure = %v, want true", reqPersist["secure"])
	}
	if v, ok := reqEphem["pausedRetentionSeconds"].(float64); !ok || int64(v) != 7200 {
		t.Fatalf("ephemeral pausedRetentionSeconds = %v, want 7200", reqEphem["pausedRetentionSeconds"])
	}
	if netMap, _ := reqEphem["network"].(map[string]any); netMap != nil {
		if _, hasAllow := netMap["allowOut"]; hasAllow {
			t.Fatalf("offline world must omit network.allowOut, got %v", netMap["allowOut"])
		}
	}

	// 3. Empty envdAccessToken fails loudly when !LegacyAPI.
	srv.emptyToken.Store(true)
	if _, err := p.Ensure(ctx, "k-notok", execenv.Spec{Owner: "alice", Label: "l1"}); err == nil || !strings.Contains(err.Error(), "envdAccessToken") {
		t.Fatalf("empty token Ensure err = %v, want envdAccessToken error", err)
	}
	srv.emptyToken.Store(false)

	// 4. Keep-alive: Open() (cacheFromDetail) preserves lastRefresh, failed POST /timeout
	// does NOT advance cached endAt (so retry after cooldown succeeds), and terminal Write extends TTL.
	w, err := p.Open(ctx, refPersist)
	if err != nil {
		t.Fatal(err)
	}
	clk.Advance(450 * time.Second) // 150s remaining (< 600/3 = 200s)
	srv.failTimeout.Store(true)
	if _, err := p.Open(ctx, refPersist); err != nil {
		t.Fatal(err)
	}
	// First attempt hits failing /timeout; endAt must stay unchanged.
	if _, err := w.FS().Resolve(ctx, "."); err != nil {
		t.Fatal(err)
	}
	srv.failTimeout.Store(false)
	clk.Advance(35 * time.Second) // past 30s failure cooldown; still < 200s remaining
	if _, err := w.FS().Resolve(ctx, "."); err != nil {
		t.Fatal(err)
	}
	srv.mu.Lock()
	tcAfterRetry := srv.timeoutCalls
	srv.mu.Unlock()
	if tcAfterRetry != 1 {
		t.Fatalf("timeoutCalls after failed attempt + retry = %d, want 1", tcAfterRetry)
	}

	// Interactive terminal Write triggers TTL refresh after clock advances past 2/3 timeout.
	term, err := p.AttachTerminal(ctx, refPersist, execenv.TermSpec{Rows: 24, Cols: 80, Argv: []string{"/bin/sh"}})
	if err != nil {
		t.Fatalf("AttachTerminal: %v", err)
	}
	clk.Advance(450 * time.Second)
	if _, err := term.Write([]byte("exit 0\n")); err != nil {
		t.Fatalf("term.Write: %v", err)
	}
	_, _ = io.Copy(io.Discard, term)
	_ = term.Close()
	srv.mu.Lock()
	tcAfterTerm := srv.timeoutCalls
	srv.mu.Unlock()
	if tcAfterTerm < 2 {
		t.Fatalf("timeoutCalls after terminal Write = %d, want >= 2", tcAfterTerm)
	}

	// 5. TTY process preserves real non-zero exit code via seal AND caps output at MaxOutputBytes.
	if err := w.Process().Start(ctx, "tty-exit7", execenv.Cmd{Script: "exit 7", TTY: true}); err != nil {
		t.Fatalf("Start tty-exit7: %v", err)
	}
	ex, err := w.Process().Wait(ctx, "tty-exit7")
	if err != nil || ex.Code != 7 {
		t.Fatalf("tty-exit7 Wait = %+v, %v; want Code=7", ex, err)
	}

	if err := w.Process().Start(ctx, "tty-cap", execenv.Cmd{Script: "i=0; while [ $i -lt 128 ]; do printf '0123456789abcdef'; i=$((i+1)); done", TTY: true}); err != nil {
		t.Fatalf("Start tty-cap: %v", err)
	}
	var got []byte
	var off int64
	for {
		ch, err := w.Process().Read(ctx, "tty-cap", off, 4096)
		if err != nil {
			t.Fatalf("Read tty-cap: %v", err)
		}
		got = append(got, ch.Data...)
		off = ch.Next
		if ch.Exit != nil {
			if ch.Exit.Code != 0 {
				t.Fatalf("tty-cap exit = %+v, want 0", ch.Exit)
			}
			break
		}
	}
	if len(got) != 1024 {
		t.Fatalf("tty-cap output length = %d, want MaxOutputBytes (1024)", len(got))
	}

	// 6. DialLoopback early stream exit before PID returns promptly without hanging.
	srv.earlyDialExit.Store(true)
	dialCtx, dialCancel := context.WithTimeout(ctx, 2*time.Second)
	defer dialCancel()
	if _, err := p.DialLoopback(dialCtx, refPersist, 8080); err == nil || errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("early dial exit err = %v, want prompt non-timeout error", err)
	}
	srv.earlyDialExit.Store(false)
}

func TestRenamer(t *testing.T) {
	t.Parallel()
	srv := newMockE2BServer(t)
	execenvtest.TestRenamer(t, func(t *testing.T) execenvtest.Subject { return newSubject(t, srv) })
}

func TestE2BLegacyAPIAndIPv6DenyOutFailClosed(t *testing.T) {
	t.Parallel()
	srv := newMockE2BServer(t)
	ctx := t.Context()

	pLegacy := newTestProvider(t, srv, func(c *e2b.Config) {
		c.LegacyAPI = true
	})
	st, err := pLegacy.DaemonStatus(ctx)
	if err != nil || st.IsolationVerified || st.StrongIsolation {
		t.Fatalf("LegacyAPI DaemonStatus = %+v, %v; want unverified and StrongIsolation=false", st, err)
	}

	// IPv4-only DenyOut (missing IPv6 loopback/ULA/link-local/transition ranges) must not certify StrongIsolation.
	pIPv4Only := newTestProvider(t, srv, func(c *e2b.Config) {
		c.DenyOut = "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,169.254.0.0/16,127.0.0.0/8"
	})
	st4, err := pIPv4Only.DaemonStatus(ctx)
	if err != nil || st4.IsolationVerified || st4.StrongIsolation {
		t.Fatalf("IPv4-only DenyOut DaemonStatus = %+v, %v; want unverified and StrongIsolation=false", st4, err)
	}

	// Blocking all IPv6 via ::/0 alongside mandatory IPv4 CIDRs satisfies StrongIsolation.
	pAllV6 := newTestProvider(t, srv, func(c *e2b.Config) {
		c.DenyOut = "10.0.0.0/8,172.16.0.0/12,192.168.0.0/16,100.64.0.0/10,169.254.0.0/16,127.0.0.0/8,::/0"
	})
	st6, err := pAllV6.DaemonStatus(ctx)
	if err != nil || !st6.IsolationVerified || !st6.StrongIsolation {
		t.Fatalf("::/0 DenyOut DaemonStatus = %+v, %v; want StrongIsolation=true", st6, err)
	}
}

func TestE2BFullMaxReadPollPayloadAtEqualMaxOutputBytes(t *testing.T) {
	t.Parallel()
	const fullPayload = 1 << 20 // posix.MaxRead
	srv := newMockE2BServer(t)
	ctx := t.Context()

	// Configure MaxOutputBytes == posix.MaxRead; poll must add headroom for
	// PollScript's header line so a full 1 MiB chunk is never truncated.
	p := newTestProvider(t, srv, func(c *e2b.Config) {
		c.MaxOutputBytes = fullPayload
	})
	ref, err := p.Ensure(ctx, "poll-full-payload", execenv.Spec{Owner: "u1", Label: "t1"})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	w, err := p.Open(ctx, ref)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	const key = execenv.StartKey("full-1m-poll")
	if err := w.Process().Start(ctx, key, execenv.Cmd{
		Script: "dd if=/dev/zero bs=1024 count=1024 2>/dev/null | tr '\\0' 'x'",
	}); err != nil {
		t.Fatalf("Start: %v", err)
	}
	if _, err := w.Process().Wait(ctx, key); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	ch, err := w.Process().Read(ctx, key, 0, fullPayload)
	if err != nil {
		t.Fatalf("Read full 1MiB chunk: %v", err)
	}
	if len(ch.Data) != fullPayload || ch.Next != fullPayload || ch.Exit == nil || ch.Exit.Code != 0 {
		t.Fatalf("Read = len=%d next=%d exit=%+v, want len=%d next=%d code=0", len(ch.Data), ch.Next, ch.Exit, fullPayload, fullPayload)
	}
}

func TestE2B_TTYAndIdleStreamKeepAliveExtendsTTL(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Unix(1_700_000_000, 0))
	srv := newMockE2BServer(t)
	srv.nowFn = clk.Now
	timeoutCh := make(chan string, 16)
	srv.mu.Lock()
	srv.onTimeout = func(sid string) {
		select {
		case timeoutCh <- sid:
		default:
		}
	}
	srv.mu.Unlock()

	p := newTestProvider(t, srv, func(c *e2b.Config) {
		c.Clock = clk
		c.TimeoutSeconds = 60 // refresh threshold = 20s remaining (>40s elapsed), heartbeat interval = 10s
	})
	ctx := t.Context()

	ref, err := p.Ensure(ctx, "tty-keepalive-world", execenv.Spec{Owner: "u1", Label: "t1"})
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}
	w, err := p.Open(ctx, ref)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	waitTimeoutRefresh := func(label string) {
		t.Helper()
		deadline := time.NewTimer(3 * time.Second)
		defer deadline.Stop()
		tick := time.NewTicker(5 * time.Millisecond)
		defer tick.Stop()
		for {
			if d, ok := clk.NextDeadline(); ok {
				clk.AdvanceTo(d)
			} else {
				clk.AdvanceTo(clk.Now().Add(10 * time.Second))
			}
			select {
			case sid := <-timeoutCh:
				if sid != ref.Handle {
					t.Fatalf("%s: timeout refresh sandbox = %q, want %q", label, sid, ref.Handle)
				}
				return
			case <-tick.C:
			case <-deadline.C:
				t.Fatalf("%s: timed out waiting for automatic POST /sandboxes/{id}/timeout", label)
			}
		}
	}

	// 1. Silent interactive TTY process (no stdin Write, no stdout output) must
	// still refresh TTL via the stream keepalive timer before TimeoutSeconds lapses.
	const key = execenv.StartKey("silent-tty-job")
	if err := w.Process().Start(ctx, key, execenv.Cmd{
		Script: "read line; printf 'got:%s\n' \"$line\"",
		TTY:    true,
	}); err != nil {
		t.Fatalf("Start silent TTY: %v", err)
	}
	waitTimeoutRefresh("silent TTY process")

	if err := w.Process().Write(ctx, key, []byte("done\n")); err != nil {
		t.Fatalf("Write silent TTY: %v", err)
	}
	ex, err := w.Process().Wait(ctx, key)
	if err != nil || ex.Code != 0 {
		t.Fatalf("Wait silent TTY = %+v, %v; want Code=0", ex, err)
	}
	if err := w.Process().Release(ctx, key); err != nil {
		t.Fatalf("Release silent TTY: %v", err)
	}

	// Drain any in-flight refresh triggered before cancel, then confirm no
	// further timers remain armed on the logical clock.
	for len(timeoutCh) > 0 {
		<-timeoutCh
	}
	srv.mu.Lock()
	callsAfterTTY := srv.timeoutCalls
	srv.mu.Unlock()
	clk.AdvanceTo(clk.Now().Add(180 * time.Second))
	if _, hasTimer := clk.NextDeadline(); hasTimer {
		t.Fatalf("unexpected pending keepalive timer after TTY process ended")
	}
	srv.mu.Lock()
	callsStillAfterTTY := srv.timeoutCalls
	srv.mu.Unlock()
	if callsStillAfterTTY != callsAfterTTY {
		t.Fatalf("timeoutCalls grew after TTY release: %d -> %d", callsAfterTTY, callsStillAfterTTY)
	}

	// 2. Idle attached terminal (no Write, no output) must also refresh TTL
	// automatically and stop refreshing once closed.
	term, err := p.AttachTerminal(ctx, ref, execenv.TermSpec{Rows: 24, Cols: 80, Argv: []string{"/bin/sh", "-c", "exec sleep 60"}})
	if err != nil {
		t.Fatalf("AttachTerminal: %v", err)
	}
	waitTimeoutRefresh("idle terminal")
	if err := term.Close(); err != nil {
		t.Fatalf("term.Close: %v", err)
	}
	for len(timeoutCh) > 0 {
		<-timeoutCh
	}
	srv.mu.Lock()
	callsAfterTerm := srv.timeoutCalls
	srv.mu.Unlock()
	clk.AdvanceTo(clk.Now().Add(180 * time.Second))
	if _, hasTimer := clk.NextDeadline(); hasTimer {
		t.Fatalf("unexpected pending keepalive timer after terminal closed")
	}
	srv.mu.Lock()
	callsStillAfterTerm := srv.timeoutCalls
	srv.mu.Unlock()
	if callsStillAfterTerm != callsAfterTerm {
		t.Fatalf("timeoutCalls grew after terminal close: %d -> %d", callsAfterTerm, callsStillAfterTerm)
	}
}
