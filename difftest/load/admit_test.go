package load

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/difftest/fakeup"
	"github.com/mochyai/difftest/newsys"
)

var admitFlag = flag.Bool("admit", false, "measure a new session's POST to RUN_STARTED under background load (make load-admit)")

const (
	// admitSessions is the background load: this many conversations, each
	// sending one turn after another for the measured phase.
	admitSessions = 32
	// admitProbes is how many new sessions are opened while the load runs.
	// Every one of them must get RUN_STARTED; their latency is reported.
	admitProbes = 8
)

// TestAdmitLatencyUnderPGLoad opens new sessions while 32 conversations
// keep the server and PostgreSQL busy, and reports how long each waited
// from POST to RUN_STARTED. The gate is the count: all must start. The
// latency qualifies the admission delay behind M171 and is never asserted.
func TestAdmitLatencyUnderPGLoad(t *testing.T) {
	if !*admitFlag {
		t.Skip("admission latency: run with -admit (make load-admit)")
	}
	admin := adminForTest(t)
	cache, _ := filepath.Abs(filepath.Join("..", ".cache"))
	bin, tree := newServer(t, cache)
	out, stamp, _ := setup(t, cache, admin)

	up, err := fakeup.Start(model)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	for c := range admitSessions {
		up.Push(backgroundLane(c), backgroundReplies(200)...)
	}
	for k := range admitProbes {
		up.Push(probeLane(k), fakeup.Reply{Text: "probe answered"})
	}
	ctx := context.Background()
	dsn, drop, err := newsys.CreateDB(ctx, admin, "admit_"+stamp)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drop(context.Background()) }()
	dir := filepath.Join(out, "runs", stamp, "admit")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	p, err := startNew(bin, dir, dsn, up.URL())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _, _ = p.stop(30 * time.Second) }()

	runCtx, stop := context.WithCancel(ctx)
	var failed atomic.Int64
	var wg sync.WaitGroup
	for c := range admitSessions {
		wg.Add(1)
		go func() {
			defer wg.Done()
			backgroundTurns(runCtx, p, c, &failed)
		}()
	}
	time.Sleep(3 * time.Second) // let the load fill the server and its pool
	probes := probeAdmission(runCtx, p, t.Logf)
	stop()
	wg.Wait()

	started := 0
	var lat []float64
	for _, d := range probes {
		if d >= 0 {
			started++
			lat = append(lat, ms(d))
		}
	}
	rep := AdmitReport{Sessions: admitSessions, Probes: admitProbes, Started: started, NewTree: tree,
		LatP50: Percentile(lat, 50), LatP95: Percentile(lat, 95), LatP99: Percentile(lat, 99),
		BackgroundFailures: int(failed.Load())}
	if raw, err := json.MarshalIndent(rep, "", "  "); err != nil {
		t.Fatal(err)
	} else if err := os.WriteFile(filepath.Join(out, "admit-"+stamp+".json"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	t.Logf("the new server %s: %d of %d new sessions started under %d background conversations; POST to RUN_STARTED p50 %.0f ms, p95 %.0f ms, p99 %.0f ms; %d background turns failed",
		tree, started, admitProbes, admitSessions, rep.LatP50, rep.LatP95, rep.LatP99, rep.BackgroundFailures)
	if started != admitProbes {
		t.Fatalf("%d of %d new sessions never got RUN_STARTED", admitProbes-started, admitProbes)
	}
}

// AdmitReport is what one admission run writes.
type AdmitReport struct {
	Sessions           int     `json:"background_conversations"`
	Probes             int     `json:"probes"`
	Started            int     `json:"started"`
	NewTree            string  `json:"new_tree"`
	LatP50             float64 `json:"post_to_run_started_p50_ms"`
	LatP95             float64 `json:"post_to_run_started_p95_ms"`
	LatP99             float64 `json:"post_to_run_started_p99_ms"`
	BackgroundFailures int     `json:"background_turn_failures"`
}

func backgroundLane(c int) string { return fmt.Sprintf("admitbg%d", c) }
func probeLane(k int) string      { return fmt.Sprintf("admitprobe%d", k) }

// backgroundReplies are n paced answers for one background conversation.
func backgroundReplies(n int) []fakeup.Reply {
	out := make([]fakeup.Reply, n)
	for i := range out {
		out[i] = fakeup.Reply{Text: fmt.Sprintf("background answer %d", i), Chunks: 4,
			Delay: 150 * time.Millisecond, Interval: 40 * time.Millisecond}
	}
	return out
}

// backgroundTurns sends one turn after another in one conversation until
// ctx ends, adding a turn a failure to failed.
func backgroundTurns(ctx context.Context, p *proc, c int, failed *atomic.Int64) {
	session := ""
	for i := 0; ctx.Err() == nil; i++ {
		lane := backgroundLane(c)
		turn := Turn{Conv: c, Index: i, Lane: lane, Token: fmt.Sprintf("bg%d-%d", c, i),
			Text: "turn " + fmt.Sprintf("bg%d-%d", c, i) + " " + fakeup.Marker(lane)}
		r := sendTurn(ctx, p, runID(), session, turn)
		if r.Session != "" {
			session = r.Session
		}
		if r.Err != "" && ctx.Err() == nil {
			failed.Add(1)
			return
		}
	}
}

// probeAdmission opens the probes at once and returns each one's POST to
// RUN_STARTED time, or -1 when it never started. The stream is closed as
// soon as RUN_STARTED arrives: the probes measure admission, not the turn.
func probeAdmission(ctx context.Context, p *proc, logf func(string, ...any)) []time.Duration {
	out := make([]time.Duration, admitProbes)
	var wg sync.WaitGroup
	for k := range admitProbes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out[k] = admitOne(ctx, p, k)
		}()
	}
	wg.Wait()
	for k, d := range out {
		if d < 0 {
			logf("probe %d never started", k)
		}
	}
	return out
}

// admitOne admits one new conversation via POST /trees, opens its native
// SSE stream, and returns when RUN_STARTED is read, or -1 on failure.
func admitOne(ctx context.Context, p *proc, k int) time.Duration {
	lane := probeLane(k)
	body := chatBody(runID(), "admit "+fakeup.Marker(lane), false, "")
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.api+"/trees", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	p.auth(req)
	sent := time.Now()
	resp, err := client.Do(req)
	if err != nil {
		return -1
	}
	admitRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return -1
	}
	var admitted admitResp
	if err := json.Unmarshal(admitRaw, &admitted); err != nil || admitted.Branch == "" || admitted.Run == "" || admitted.Queued {
		return -1
	}
	sreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.api+"/branches/"+admitted.Branch+"/events?run="+admitted.Run, nil)
	sreq.Header.Set("Accept", "text/event-stream")
	p.auth(sreq)
	sresp, err := client.Do(sreq)
	if err != nil {
		return -1
	}
	defer sresp.Body.Close()
	if sresp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, sresp.Body)
		return -1
	}
	var at time.Duration = -1
	_ = readSSE(sresp.Body, func(data []byte) bool {
		var ev struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(data, &ev) == nil && ev.Type == "RUN_STARTED" {
			at = time.Since(sent)
			return false
		}
		return true
	})
	return at
}
