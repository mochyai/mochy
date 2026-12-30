package wire

import (
	"context"
	"errors"
	"net"
	"net/http"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	hostdomain "github.com/mochyai/mochy/internal/host/domain"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var errBoom = errors.New("boom")

// workerFake records the worker calls in order.
type workerFake struct {
	mu    sync.Mutex
	log   *[]string
	grace time.Duration
}

func (w *workerFake) add(s string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	*w.log = append(*w.log, s)
}

func (w *workerFake) Start(context.Context) { w.add("work start") }
func (w *workerFake) Drain(_ context.Context, grace time.Duration) int {
	w.grace = grace
	w.add("work drain")
	return 0
}

func TestRuntimeLifecycle(t *testing.T) {
	t.Parallel()
	var log []string
	w := &workerFake{log: &log}
	step := func(name string) func(context.Context) error {
		return func(context.Context) error { w.add(name); return nil }
	}
	h := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusTeapot) })
	rt := NewRuntime("127.0.0.1:0", h, w, step("resolve owner"), step("register machine"))
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	resp, err := testClient.Get("http://" + rt.Addr() + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusTeapot {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	select {
	case <-rt.DrainSignal():
		t.Fatal("drain signal closed before Drain")
	default:
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for range 2 {
		if err := rt.Drain(ctx); err != nil {
			t.Fatal(err)
		}
	}
	<-rt.DrainSignal()
	if w.grace <= 0 || w.grace > 5*time.Second {
		t.Fatalf("grace = %v", w.grace)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("second Close: %v", err)
	}
	if c, err := net.DialTimeout("tcp", rt.Addr(), time.Second); err == nil {
		c.Close()
		t.Fatal("listener still accepts after Close")
	}
	want := []string{"resolve owner", "register machine", "work start", "work drain", "work drain"}
	if !slices.Equal(log, want) {
		t.Fatalf("order = %v, want %v", log, want)
	}
}

func TestRuntimeStepFailureStopsStart(t *testing.T) {
	t.Parallel()
	var log []string
	w := &workerFake{log: &log}
	rt := NewRuntime("127.0.0.1:0", http.NotFoundHandler(), w,
		func(context.Context) error { return errBoom },
		func(context.Context) error { t.Fatal("ran past a failed step"); return nil })
	if err := rt.Start(t.Context()); !errors.Is(err, errBoom) {
		t.Fatalf("Start = %v", err)
	}
	if rt.Addr() != "" || len(log) != 0 {
		t.Fatalf("listened or started work: %q %v", rt.Addr(), log)
	}
	if err := rt.Drain(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
}

// blockingWorker waits for its Drain ctx to expire so we can prove Runtime.Drain
// preserves a shutdown reserve for srv.Shutdown rather than letting work.Drain
// consume the entire deadline.
type blockingWorker struct {
	grace atomic.Int64
}

func (*blockingWorker) Start(context.Context) {}
func (w *blockingWorker) Drain(ctx context.Context, grace time.Duration) int {
	w.grace.Store(int64(grace))
	<-ctx.Done()
	return 1
}

func TestRuntimeDrainPreservesHTTPShutdownBudget(t *testing.T) {
	t.Parallel()
	inFlight := make(chan struct{})
	release := make(chan struct{})
	h := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		close(inFlight)
		<-release
		rw.WriteHeader(http.StatusOK)
	})
	bw := &blockingWorker{}
	rt := NewRuntime("127.0.0.1:0", h, bw)
	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := rt.Close(); err != nil {
			t.Error(err)
		}
	}()

	reqDone := make(chan error, 1)
	go func() {
		resp, err := testClient.Get("http://" + rt.Addr() + "/")
		if err == nil {
			resp.Body.Close()
		}
		reqDone <- err
	}()
	<-inFlight

	ctx, cancel := context.WithTimeout(t.Context(), 800*time.Millisecond)
	defer cancel()
	drainDone := make(chan error, 1)
	go func() { drainDone <- rt.Drain(ctx) }()

	// Release the HTTP request once work.Drain finishes and srv.Shutdown is waiting.
	timer := time.NewTimer(650 * time.Millisecond)
	defer timer.Stop()
	<-timer.C
	close(release)

	if err := <-drainDone; !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Runtime.Drain = %v, want context.DeadlineExceeded for forced work attempts", err)
	}
	if err := <-reqDone; err != nil {
		t.Fatalf("in-flight HTTP request failed during graceful shutdown: %v", err)
	}
	if got := time.Duration(bw.grace.Load()); got <= 0 || got >= 800*time.Millisecond {
		t.Fatalf("work.Drain grace = %v, want strictly less than total 800ms deadline", got)
	}
}

func TestCapsCacheServesLockFreeAndRefreshesInBackground(t *testing.T) {
	t.Parallel()
	clk := logicalclock.New(time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC))
	var calls atomic.Int32
	refreshed := make(chan int32, 4)
	cache := newCapsCache(clk, 30*time.Second, func(context.Context) hostdomain.Capabilities {
		n := calls.Add(1)
		iso := n >= 2
		select {
		case refreshed <- n:
		default:
		}
		return hostdomain.Capabilities{IsolationAvailable: iso}
	})

	// Prime synchronously before listening.
	cache.Refresh(t.Context())
	if got := cache.Load(); got.IsolationAvailable {
		t.Fatalf("primed caps = %+v, want IsolationAvailable=false", got)
	}
	// Repeated Loads must never invoke refresh inline.
	for range 10 {
		_ = cache.Load()
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("inline Load triggered refresh: calls = %d, want 1", got)
	}
	<-refreshed // consume prime signal

	runCtx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache.Run(runCtx)
	}()

	// Wait until Run registers its timer, then advance the logical clock.
	deadline := time.Now().Add(5 * time.Second)
	var nextDL time.Time
	for {
		if dl, ok := clk.NextDeadline(); ok {
			nextDL = dl
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for capsCache.Run to arm its timer")
		}
		runtime.Gosched()
	}
	clk.AdvanceTo(nextDL)
	select {
	case n := <-refreshed:
		if n != 2 {
			t.Fatalf("background refresh call = %d, want 2", n)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for background capabilities refresh")
	}
	storeDeadline := time.Now().Add(5 * time.Second)
	for {
		if dl, ok := clk.NextDeadline(); ok && dl.After(nextDL) {
			break
		}
		if time.Now().After(storeDeadline) {
			t.Fatal("timed out waiting for capsCache.Run to store refreshed snapshot and re-arm timer")
		}
		runtime.Gosched()
	}
	if got := cache.Load(); !got.IsolationAvailable {
		t.Fatalf("refreshed caps = %+v, want IsolationAvailable=true", got)
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("capsCache.Run did not stop on context cancel")
	}
}

func TestRuntimeDedicatedPreviewListener(t *testing.T) {
	t.Parallel()
	var log []string
	w := &workerFake{log: &log}
	mainH := http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) { rw.WriteHeader(http.StatusOK) })

	rt := NewRuntime("127.0.0.1:0", mainH, w)
	rt.previewListens = []string{"127.0.0.1:0", "127.0.0.1:0"}
	rt.previewHandlerFor = func(port uint16) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
			rw.Header().Set("X-Preview-Port", strconv.Itoa(int(port)))
			rw.WriteHeader(http.StatusAccepted)
		})
	}
	var callbackOrder []string
	var boundPreviewPorts []uint16
	rt.onPreviewListen = func(ports []uint16) {
		boundPreviewPorts = ports
		callbackOrder = append(callbackOrder, "preview")
	}
	rt.onListen = func(uint16) {
		callbackOrder = append(callbackOrder, "main")
	}

	if err := rt.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	addrs := strings.Split(rt.PreviewAddr(), ",")
	if len(addrs) != 2 || len(boundPreviewPorts) != 2 || boundPreviewPorts[0] == 0 || boundPreviewPorts[1] == 0 || boundPreviewPorts[0] == boundPreviewPorts[1] {
		t.Fatalf("PreviewAddr=%q boundPreviewPorts=%v", rt.PreviewAddr(), boundPreviewPorts)
	}
	if !slices.Equal(callbackOrder, []string{"preview", "main"}) {
		t.Fatalf("callbackOrder = %v, want [preview main]", callbackOrder)
	}

	respMain, err := testClient.Get("http://" + rt.Addr() + "/")
	if err != nil {
		t.Fatal(err)
	}
	respMain.Body.Close()
	if respMain.StatusCode != http.StatusOK {
		t.Fatalf("main status = %d, want 200", respMain.StatusCode)
	}

	for i, addr := range addrs {
		respPreview, err := testClient.Get("http://" + addr + "/")
		if err != nil {
			t.Fatal(err)
		}
		respPreview.Body.Close()
		if respPreview.StatusCode != http.StatusAccepted || respPreview.Header.Get("X-Preview-Port") != strconv.Itoa(int(boundPreviewPorts[i])) {
			t.Fatalf("preview[%d] status=%d header=%q want 202 %d", i, respPreview.StatusCode, respPreview.Header.Get("X-Preview-Port"), boundPreviewPorts[i])
		}
	}

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := rt.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if err := rt.Close(); err != nil {
		t.Fatal(err)
	}
	for _, addr := range addrs {
		if c, err := net.DialTimeout("tcp", addr, time.Second); err == nil {
			c.Close()
			t.Fatalf("preview listener %s still accepts after Close", addr)
		}
	}
}
