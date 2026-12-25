//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// End-to-end verification of slow-TTFT manual notice (with first-token
// recovery) and slow-TTFT automatic channel switch (without blaming any
// channel), observed exclusively through external SSE notices and subsequent
// retry behavior.
func TestSlowTTFTNoticeAndAutoSwitch(t *testing.T) {
	t.Parallel()
	first, second, sentinel := fakeoai.New(t), fakeoai.New(t), fakeoai.New(t)
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"))

	// Bind three channels in order: first, second, and an untouched healthy
	// sentinel. Keeping a guaranteed-healthy channel downstream ensures a
	// mistakenly blamed first or second channel only gets SuspectRetries=1 (2
	// attempts) and fails over after two 503s, whereas an unblamed cold channel
	// gets FastRetries=2 (3 attempts) and succeeds on the third attempt.
	var model struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	s.call(http.MethodPost, "/api/catalog", map[string]any{
		"name": "Fake", "capabilities": map[string]any{
			"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192,
		},
	}, http.StatusCreated, &model)
	keys := make([]string, 3)
	for i, ch := range []struct {
		name string
		up   *fakeoai.Server
	}{{"first", first}, {"second", second}, {"sentinel", sentinel}} {
		var created struct {
			ID string `json:"id"`
		}
		s.call(http.MethodPost, "/api/channels", map[string]any{
			"name": ch.name, "base_url": ch.up.URL(), "format": "openai",
			"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-" + ch.name},
		}, http.StatusCreated, &created)
		s.call(http.MethodPost, "/api/catalog/"+model.ID+"/bind", map[string]any{
			"version": model.Version, "channel": created.ID, "upstream": upstreamModel,
		}, http.StatusOK, &model)
		keys[i] = created.ID
	}
	firstKey, secondKey, sentinelKey := keys[0], keys[1], keys[2]
	var ag struct {
		ID string `json:"id"`
	}
	s.call(http.MethodPost, "/api/agents", map[string]any{"id": "e2e",
		"spec": map[string]any{"name": "e2e", "instructions": "You are a test agent.", "model": model.ID,
			"mode": "chat", "tool_groups": []string{}, "skills": []string{}},
	}, http.StatusCreated, &ag)
	preset := ag.ID

	reorder := func(order ...string) {
		t.Helper()
		s.call(http.MethodPost, "/api/catalog/"+model.ID+"/reorder", map[string]any{
			"version": model.Version, "order": order,
		}, http.StatusOK, &model)
	}
	probeUnblamed := func(branch, label, chName string, target *fakeoai.Server, order ...string) {
		t.Helper()
		reorder(order...)
		before := chatCalls(target)
		// Two 503s followed by success: a suspect channel exhausts its 2-attempt
		// probe and switches away, while an unblamed cold channel succeeds on
		// attempt 3 silently with zero fallbacks.
		target.Enqueue(fakeoai.Fail(503, "brief blip 1"), fakeoai.Fail(503, "brief blip 2"), fakeoai.Text("healthy "+chName))
		probeAdm := s.send(branch, preset, "probe "+label+" "+chName)
		probeEs := s.follow(probeAdm, "").toEndBy(t, time.Now().Add(30*time.Second))
		if end := probeEs[len(probeEs)-1]; end.Type != "RUN_FINISHED" || text(probeEs) != "healthy "+chName {
			t.Fatalf("%s %s health probe ended with %s, text %q", label, chName, end.Raw, text(probeEs))
		}
		if got := chatCalls(target) - before; got != 3 {
			t.Fatalf("%s %s probe calls = %d, want 3 (unblamed cold budget)", label, chName, got)
		}
		if notices := modelNotices(t, probeEs); len(notices) != 0 {
			t.Fatalf("%s %s notices = %v, want none (silent cold retry, no fallback)", label, chName, notices)
		}
	}

	// Manual mode (slow_ttft_auto: false): emit slow_ttft notice after 5s, keep
	// waiting, and complete on the first channel once its first token arrives.
	s.call(http.MethodPut, "/api/routing-policy", map[string]any{
		"sticky_ttl_sec":          0,
		"slow_ttft_sec":           5,
		"slow_ttft_auto":          false,
		"first_frame_timeout_sec": 20,
	}, http.StatusOK, nil)

	gate1 := fakeoai.NewGate()
	t.Cleanup(gate1.Release)
	first.Enqueue(fakeoai.Reply{Content: []string{"from first"}, Hold: gate1, HoldBefore: 0})
	adm := s.newTree(preset, "slow manual")
	st := s.follow(adm, "")

	var retryVal struct {
		Reason     string `json:"reason"`
		Channel    string `json:"channel"`
		ProviderID string `json:"provider_id"`
		Switchable bool   `json:"switchable"`
		DelayMs    int64  `json:"delay_ms"`
	}
	before := st.until(t, func(e event) bool {
		if e.Type != "CUSTOM" || e.Name != "run_retry" {
			return false
		}
		if err := json.Unmarshal(e.Value, &retryVal); err != nil {
			t.Fatalf("run_retry %s: %v", e.Value, err)
		}
		return retryVal.Reason == "slow_ttft"
	})
	if retryVal.Channel != "first" || retryVal.ProviderID != firstKey || !retryVal.Switchable || retryVal.DelayMs != 5000 {
		t.Fatalf("slow_ttft retry = %+v", retryVal)
	}
	gate1.Release()
	es := append(before, st.toEndBy(t, time.Now().Add(30*time.Second))...)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "from first" {
		t.Fatalf("manual slow run ended with %s, text %q", end.Raw, text(es))
	}
	for _, e := range es {
		if e.Type == "CUSTOM" && e.Name == "provider_fallback" {
			t.Fatalf("unexpected fallback during manual recovery: %s", e.Raw)
		}
	}
	if chatCalls(first) != 1 || chatCalls(second) != 0 || chatCalls(sentinel) != 0 {
		t.Fatalf("calls=%d/%d/%d, want 1/0/0", chatCalls(first), chatCalls(second), chatCalls(sentinel))
	}

	// Prove externally that manual slow-TTFT recovery blamed neither first nor
	// second: each channel survives two transient 503s (FastRetries=2) while
	// sentinel remains a healthy fallback downstream.
	probeUnblamed(adm.Branch, "manual", "first", first, firstKey, secondKey, sentinelKey)
	probeUnblamed(adm.Branch, "manual", "second", second, secondKey, firstKey, sentinelKey)
	reorder(firstKey, secondKey, sentinelKey)

	// Auto mode (slow_ttft_auto: true): switch to second after 5s with reason
	// slow_ttft, no retries, and no channel health blame.
	s.call(http.MethodPut, "/api/routing-policy", map[string]any{
		"sticky_ttl_sec":          0,
		"slow_ttft_sec":           5,
		"slow_ttft_auto":          true,
		"first_frame_timeout_sec": 20,
	}, http.StatusOK, nil)

	firstBeforeAuto, secondBeforeAuto := chatCalls(first), chatCalls(second)
	gate2 := fakeoai.NewGate()
	t.Cleanup(gate2.Release)
	first.Enqueue(fakeoai.Reply{Content: []string{"too slow"}, Hold: gate2, HoldBefore: 0})
	second.Enqueue(fakeoai.Text("from second"))
	adm2 := s.send(adm.Branch, preset, "slow auto")
	es2 := s.follow(adm2, "").toEndBy(t, time.Now().Add(30*time.Second))
	if end := es2[len(es2)-1]; end.Type != "RUN_FINISHED" || text(es2) != "from second" {
		t.Fatalf("auto slow run ended with %s, text %q", end.Raw, text(es2))
	}
	var fbCount, retryCount int
	var fb struct {
		FromID string `json:"from_provider_id"`
		ToID   string `json:"to_provider_id"`
		Reason string `json:"reason"`
	}
	for _, e := range es2 {
		if e.Type == "CUSTOM" && e.Name == "run_retry" {
			retryCount++
		}
		if e.Type == "CUSTOM" && e.Name == "provider_fallback" {
			fbCount++
			if err := json.Unmarshal(e.Value, &fb); err != nil {
				t.Fatalf("provider_fallback %s: %v", e.Value, err)
			}
		}
	}
	if retryCount != 0 || fbCount != 1 || fb.FromID != firstKey || fb.ToID != secondKey || fb.Reason != "slow_ttft" {
		t.Fatalf("retries=%d fbCount=%d fb=%+v", retryCount, fbCount, fb)
	}
	if chatCalls(first) != firstBeforeAuto+1 || chatCalls(second) != secondBeforeAuto+1 || chatCalls(sentinel) != 0 {
		t.Fatalf("calls=%d/%d/%d, want %d/%d/0", chatCalls(first), chatCalls(second), chatCalls(sentinel), firstBeforeAuto+1, secondBeforeAuto+1)
	}

	// Prove externally that auto slow-TTFT switch blamed neither first nor second.
	probeUnblamed(adm.Branch, "auto", "first", first, firstKey, secondKey, sentinelKey)
	probeUnblamed(adm.Branch, "auto", "second", second, secondKey, firstKey, sentinelKey)
	if chatCalls(sentinel) != 0 {
		t.Fatalf("sentinel calls = %d, want 0", chatCalls(sentinel))
	}
}

// End-to-end verification of the first-frame timeout redline: after emitting a
// slow-TTFT notice at 5s, hitting the 10s redline aborts without retrying,
// switches with reason first_frame_timeout, and marks the channel suspect (a
// subsequent 503 fails over after silent suspect probing without visible
// run_retry notices).
func TestFirstFrameTimeoutRedline(t *testing.T) {
	t.Parallel()
	first, second := fakeoai.New(t), fakeoai.New(t)
	s := startServer(t, "server", sqliteEngine.dsn(t), filepath.Join(t.TempDir(), "state"))
	preset, firstKey, secondKey := s.configureTwo(first, second)

	s.call(http.MethodPut, "/api/routing-policy", map[string]any{
		"sticky_ttl_sec":          0,
		"slow_ttft_sec":           5,
		"slow_ttft_auto":          false,
		"first_frame_timeout_sec": 10,
	}, http.StatusOK, nil)

	gate := fakeoai.NewGate()
	t.Cleanup(gate.Release)
	first.Enqueue(fakeoai.Reply{Content: []string{"hung"}, Hold: gate, HoldBefore: 0})
	second.Enqueue(fakeoai.Text("rescued"))
	adm := s.newTree(preset, "redline")
	es := s.follow(adm, "").toEndBy(t, time.Now().Add(30*time.Second))
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" || text(es) != "rescued" {
		t.Fatalf("redline run ended with %s, text %q", end.Raw, text(es))
	}
	var gotSlowRetry bool
	var fb struct {
		FromID string `json:"from_provider_id"`
		ToID   string `json:"to_provider_id"`
		Reason string `json:"reason"`
	}
	fbCount := 0
	for _, e := range es {
		if e.Type == "CUSTOM" && e.Name == "run_retry" {
			var r struct {
				Reason  string `json:"reason"`
				DelayMs int64  `json:"delay_ms"`
			}
			if err := json.Unmarshal(e.Value, &r); err != nil {
				t.Fatalf("run_retry %s: %v", e.Value, err)
			}
			if r.Reason == "slow_ttft" && r.DelayMs == 5000 {
				gotSlowRetry = true
			}
		}
		if e.Type == "CUSTOM" && e.Name == "provider_fallback" {
			fbCount++
			if err := json.Unmarshal(e.Value, &fb); err != nil {
				t.Fatalf("provider_fallback %s: %v", e.Value, err)
			}
		}
	}
	if !gotSlowRetry || fbCount != 1 || fb.FromID != firstKey || fb.ToID != secondKey || fb.Reason != "first_frame_timeout" {
		t.Fatalf("gotSlowRetry=%v fbCount=%d fb=%+v", gotSlowRetry, fbCount, fb)
	}
	if chatCalls(first) != 1 || chatCalls(second) != 1 {
		t.Fatalf("calls=%d/%d, want 1/1 (no retries after redline)", chatCalls(first), chatCalls(second))
	}

	// Prove externally that the redline blamed first: the next run probes
	// first silently with the short suspect budget (2 attempts, zero run_retry
	// notices) and falls back to second.
	first.Enqueue(fakeoai.Fail(503, "still down"), fakeoai.Fail(503, "still down"))
	second.Enqueue(fakeoai.Text("suspect fallback"))
	adm2 := s.send(adm.Branch, preset, "check blamed")
	es2 := s.follow(adm2, "").toEndBy(t, time.Now().Add(30*time.Second))
	if end := es2[len(es2)-1]; end.Type != "RUN_FINISHED" || text(es2) != "suspect fallback" {
		t.Fatalf("suspect probe run ended with %s, text %q", end.Raw, text(es2))
	}
	if notices := modelNotices(t, es2); len(notices) != 1 || notices[0] != "fallback:first>second:retries_exhausted" {
		t.Fatalf("notices = %v, want silent suspect probe fallback only", notices)
	}
	if chatCalls(first) != 3 || chatCalls(second) != 2 {
		t.Fatalf("calls=%d/%d, want 3/2 (1 redline + 2 suspect probe attempts on first)", chatCalls(first), chatCalls(second))
	}
}
