package load

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/difftest/fakeup"
	"github.com/mochyai/difftest/newsys"
)

var fanoutFlag = flag.Bool("fanout", false, "200 run readers over 20 branches and 50 activity readers on two instances (make load-fanout)")

// fanoutClient opens every connection for the fanout run and closes it with
// its stream: an idle keep-alive connection would keep a server goroutine
// alive and hide whether the handlers returned to baseline.
var fanoutClient = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}}

const (
	// fanoutBranches are running conversations; fanoutPerBranch readers
	// follow each of them, and fanoutActivity follow the activity feed.
	fanoutBranches  = 20
	fanoutPerBranch = 10
	fanoutActivity  = 50
)

// fanoutDeliveryBudget is the p99 from releasing the held answer to a
// reader seeing the run finish. The plan's line is 2 s on an idle host.
// DIFFTEST_FANOUT_DELIVERY_BUDGET overrides it, for a loaded host where the
// same fanout measured over the line.
func fanoutDeliveryBudget() time.Duration {
	if v := os.Getenv("DIFFTEST_FANOUT_DELIVERY_BUDGET"); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return 2 * time.Second
}

// reader is one run stream reader: the branch it follows, its body, the
// frames it read and when it read RUN_FINISHED.
type reader struct {
	branch int
	conn   io.ReadCloser
	frames []string
	at     time.Time
}

// TestLoadFanout holds 20 branches mid-round on two single-form
// processes sharing one PostgreSQL, attaches 200 run readers and 50
// activity readers, releases the answers and checks that every reader of a
// branch saw the identical frame sequence, that p99 delivery is within the
// budget, that no connection is held idle in a transaction while readers
// wait, and that the servers' goroutines return to their baseline.
func TestLoadFanout(t *testing.T) {
	if !*fanoutFlag {
		t.Skip("fanout load: run with -fanout (make load-fanout)")
	}
	t.Setenv("DIFFTEST_PPROF", "1")
	admin := adminForTest(t)
	cache, _ := filepath.Abs(filepath.Join("..", ".cache"))
	bin, tree := newServer(t, cache)
	out, stamp, _ := setup(t, cache, admin)
	up, err := fakeup.Start(model)
	if err != nil {
		t.Fatal(err)
	}
	defer up.Close()
	gates := make([]string, fanoutBranches)
	for b := range fanoutBranches {
		gates[b] = fmt.Sprintf("fanout%d", b)
		lanes := fmt.Sprintf("fanout%d", b)
		up.Push(lanes, fakeup.Reply{Text: "answer " + lanes + strings.Repeat(" chunk", 4), Chunks: 4,
			Delay: 20 * time.Millisecond, Interval: 20 * time.Millisecond, Gate: gates[b]})
	}
	dsn, drop, err := newsys.CreateDB(context.Background(), admin, "fanout_"+stamp)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = drop(context.Background()) }()
	nodes, err := startNodes(bin, filepath.Join(out, "runs", stamp, "fanout"), dsn, up.URL(), 2, false)
	if err != nil {
		t.Fatal(err)
	}
	defer stopNodes(nodes)
	// A model call before the baseline leaves the server's idle upstream
	// connection in it, so the same count at the end is not a difference.
	for _, n := range nodes {
		warmNode(t, n.p, 16) // grow the pool and upstream pool to their steady size
	}
	time.Sleep(2 * time.Second)
	baselines := make([]int, len(nodes))
	for i, n := range nodes {
		if baselines[i], err = newsys.Goroutines(n.p.pprof); err != nil {
			t.Fatal(err)
		}
	}

	// One running conversation per branch, spread over the two instances.
	sessions := make([]string, fanoutBranches)
	runIDs := make([]string, fanoutBranches)
	held := make([]chan struct{}, fanoutBranches)
	for b := range fanoutBranches {
		n := nodes[b%len(nodes)].p
		sessions[b], runIDs[b], held[b], err = startHeldBranch(context.Background(), n, b)
		if err != nil {
			t.Fatal(err)
		}
	}

	// Attach the readers, all of them, before releasing anything.
	readers := make([]*reader, 0, fanoutBranches*fanoutPerBranch)
	var wg sync.WaitGroup
	for b := range fanoutBranches {
		for range fanoutPerBranch {
			n := nodes[b%len(nodes)].p
			req, _ := http.NewRequest(http.MethodGet, n.api+"/branches/"+sessions[b]+"/events?run="+runIDs[b], nil)
			req.Header.Set("Accept", "text/event-stream")
			n.auth(req)
			resp, err := fanoutClient.Do(req)
			if err != nil {
				t.Fatalf("reader of branch %d: %v", b, err)
			}
			if resp.StatusCode != http.StatusOK {
				resp.Body.Close()
				t.Fatalf("reader of branch %d: status %d", b, resp.StatusCode)
			}
			r := &reader{branch: b, conn: resp.Body}
			readers = append(readers, r)
			wg.Add(1)
			go func() {
				defer wg.Done()
				r.frames, r.at = readRunStream(r.conn, "RUN_FINISHED", 2*time.Minute)
				r.conn.Close()
			}()
		}
	}
	activityConns := make([]io.ReadCloser, 0, fanoutActivity)
	for i := range fanoutActivity {
		n := nodes[i%len(nodes)].p
		req, _ := http.NewRequest(http.MethodGet, n.api+"/activity/stream", nil)
		req.Header.Set("Accept", "text/event-stream")
		n.auth(req)
		resp, err := fanoutClient.Do(req)
		if err != nil {
			t.Fatalf("activity reader: %v", err)
		}
		activityConns = append(activityConns, resp.Body)
	}
	for _, c := range activityConns {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = io.Copy(io.Discard, c)
		}()
	}
	time.Sleep(3 * time.Second) // every reader is attached and subscribed before anything is released

	// No backend may sit idle in a transaction while the readers wait.
	if n := idleInTransaction(t, admin, dsn); n != 0 {
		t.Errorf("%d database connections idle in a transaction while readers wait", n)
	}

	released := time.Now()
	for b := range fanoutBranches {
		if err := up.Release(gates[b]); err != nil {
			t.Fatal(err)
		}
	}
	for b := range held {
		<-held[b]
	}
	for _, c := range activityConns {
		c.Close()
	}
	wg.Wait()

	// Each branch: every reader saw the same frames, in the same order.
	byBranch := map[int][][]string{}
	for _, r := range readers {
		byBranch[r.branch] = append(byBranch[r.branch], r.frames)
	}
	var delivery []float64
	bad := 0
	for b, seqs := range byBranch {
		want := seqs[0]
		delivery = append(delivery, readersAt(readers, b, released)...)
		for _, got := range seqs[1:] {
			if i, af, bf := firstFrameDiff(want, got); i >= 0 {
				if bad == 0 {
					t.Logf("branch %d: frame %d differs (%d vs %d frames): want %.120q got %.120q", b, i, len(want), len(got), af, bf)
				}
				bad++
				break
			}
		}
		if len(want) == 0 {
			t.Errorf("branch %d: readers saw no frame", b)
		}
	}
	if bad > 0 {
		t.Errorf("%d of %d branches had readers with different frame sequences", bad, len(byBranch))
	}
	p99 := Percentile(delivery, 99)
	budget := fanoutDeliveryBudget()
	t.Logf("fanout on the new server %s: %d run readers over %d branches and %d activity readers; delivery p99 %.0f ms, budget %.0f ms",
		tree, len(readers), fanoutBranches, fanoutActivity, p99, ms(budget))
	if p99 > ms(budget) {
		t.Errorf("p99 delivery %.0f ms over the %.0f ms budget", p99, ms(budget))
	}
	for i, n := range nodes {
		if err := waitGoroutines(n.p, baselines[i], 15*time.Second); err != nil {
			t.Errorf("%v", err)
			dumpGoroutines(t, n.p)
		}
	}
}

// readersAt are the delivery times of branch b's readers: when each read
// RUN_FINISHED after the answers were released.
func readersAt(readers []*reader, branch int, released time.Time) []float64 {
	var out []float64
	for _, r := range readers {
		if r.branch != branch {
			continue
		}
		if r.at.IsZero() {
			out = append(out, 1e9) // never saw the run finish: over any budget
			continue
		}
		out = append(out, ms(r.at.Sub(released)))
	}
	return out
}

// warmNode sends calls model-backed turns at once and reads them to their
// ends, so the server's pool and upstream client have reached the size they
// keep before the goroutine baseline is taken.
func warmNode(t *testing.T, p *proc, calls int) {
	t.Helper()
	var wg sync.WaitGroup
	for range calls {
		wg.Add(1)
		go func() {
			defer wg.Done()
			raw, _ := json.Marshal(chatBody(runID(), "warm", false, ""))
			ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.api+"/trees", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Accept", "application/json")
			p.auth(req)
			resp, err := fanoutClient.Do(req)
			if err != nil {
				t.Errorf("warm-up: %v", err)
				return
			}
			admitRaw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			if resp.StatusCode != http.StatusAccepted {
				t.Errorf("warm-up: status %d", resp.StatusCode)
				return
			}
			var admitted admitResp
			if err := json.Unmarshal(admitRaw, &admitted); err != nil || admitted.Branch == "" || admitted.Run == "" || admitted.Queued {
				t.Errorf("warm-up: bad admit %s", strings.TrimSpace(string(admitRaw)))
				return
			}
			sreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.api+"/branches/"+admitted.Branch+"/events?run="+admitted.Run, nil)
			sreq.Header.Set("Accept", "text/event-stream")
			p.auth(sreq)
			sresp, err := fanoutClient.Do(sreq)
			if err != nil {
				t.Errorf("warm-up stream: %v", err)
				return
			}
			defer sresp.Body.Close()
			if sresp.StatusCode != http.StatusOK {
				t.Errorf("warm-up stream: status %d", sresp.StatusCode)
				return
			}
			if _, err := readRunFinished(sresp.Body); err != nil {
				t.Errorf("warm-up: %v", err)
			}
		}()
	}
	wg.Wait()
}

// readRunFinished reads until RUN_FINISHED.
func readRunFinished(body io.Reader) ([]string, error) {
	var frames []string
	err := readSSE(body, func(data []byte) bool {
		ev := string(data)
		frames = append(frames, ev)
		var e struct {
			Type string `json:"type"`
		}
		return json.Unmarshal(data, &e) != nil || e.Type != "RUN_FINISHED"
	})
	return frames, err
}

// startHeldBranch opens one conversation on p and waits for RUN_STARTED,
// returning its branch id, run id, and a channel closed when the run ends.
// The model reply is gated, so the run stays open until the gate is released.
func startHeldBranch(ctx context.Context, p *proc, b int) (string, string, chan struct{}, error) {
	raw, _ := json.Marshal(chatBody(runID(), "branch "+strconv.Itoa(b)+" "+fakeup.Marker(fmt.Sprintf("fanout%d", b)), false, ""))
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, p.api+"/trees", bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	p.auth(req)
	resp, err := fanoutClient.Do(req)
	if err != nil {
		return "", "", nil, err
	}
	admitRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return "", "", nil, fmt.Errorf("branch %d: status %d", b, resp.StatusCode)
	}
	var admitted admitResp
	if err := json.Unmarshal(admitRaw, &admitted); err != nil || admitted.Branch == "" || admitted.Run == "" || admitted.Queued {
		return "", "", nil, fmt.Errorf("branch %d: bad admit %s", b, strings.TrimSpace(string(admitRaw)))
	}
	sreq, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.api+"/branches/"+admitted.Branch+"/events?run="+admitted.Run, nil)
	sreq.Header.Set("Accept", "text/event-stream")
	p.auth(sreq)
	sresp, err := fanoutClient.Do(sreq)
	if err != nil {
		return "", "", nil, err
	}
	if sresp.StatusCode != http.StatusOK {
		sresp.Body.Close()
		return "", "", nil, fmt.Errorf("branch %d stream: status %d", b, sresp.StatusCode)
	}
	session := make(chan string, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer sresp.Body.Close()
		var once sync.Once
		_ = readSSE(sresp.Body, func(data []byte) bool {
			var ev struct {
				Type      string `json:"type"`
				SessionID string `json:"sessionId"`
			}
			if json.Unmarshal(data, &ev) != nil {
				return true
			}
			switch ev.Type {
			case "RUN_STARTED":
				once.Do(func() { session <- ev.SessionID })
			case "RUN_FINISHED", "RUN_ERROR":
				return false
			}
			return true
		})
	}()
	select {
	case id := <-session:
		if id == "" {
			id = admitted.Branch
		}
		return id, admitted.Run, done, nil
	case <-time.After(30 * time.Second):
		return "", "", nil, fmt.Errorf("branch %d never started", b)
	}
}

// readRunStream reads SSE events until the one of type through and returns
// them and when it read that one.
func readRunStream(body io.ReadCloser, through string, timeout time.Duration) ([]string, time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	done := make(chan struct{})
	var frames []string
	var at time.Time
	go func() {
		defer close(done)
		sc := bufio.NewScanner(body)
		sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
		var data []string
		flush := func() bool {
			if len(data) == 0 {
				return true
			}
			ev := strings.Join(data, "\n")
			data = data[:0]
			frames = append(frames, canonicalFrame(ev))
			var e struct {
				Type string `json:"type"`
			}
			if json.Unmarshal([]byte(ev), &e) == nil && e.Type == through {
				at = time.Now()
				return false
			}
			return true
		}
		for sc.Scan() {
			line := sc.Text()
			if line == "" {
				if !flush() {
					return
				}
				continue
			}
			if v, ok := strings.CutPrefix(line, "data:"); ok {
				data = append(data, strings.TrimPrefix(v, " "))
			}
		}
		flush()
	}()
	select {
	case <-done:
	case <-ctx.Done():
		body.Close()
		<-done
	}
	return frames, at
}

// dumpGoroutines logs the server's goroutine profile, for a count that did
// not come back, so the stack holding the extra ones is visible.
func dumpGoroutines(t *testing.T, p *proc) {
	t.Helper()
	resp, err := http.Get("http://" + p.pprof + "/debug/pprof/goroutine?debug=1")
	if err != nil {
		t.Logf("goroutine profile: %v", err)
		return
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Logf("goroutine profile: %v", err)
		return
	}
	lines := strings.Split(string(raw), "\n")
	t.Logf("goroutines:\n%s", strings.Join(lines[:min(len(lines), 80)], "\n"))
}

// waitGoroutines waits until p's goroutine count is within 5% of base.
func waitGoroutines(p *proc, base int, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	var now int
	for {
		var err error
		if now, err = newsys.Goroutines(p.pprof); err != nil {
			return err
		}
		if withinGoroutines(base, now) {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("goroutines did not return to baseline: %d -> %d", base, now)
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func withinGoroutines(base, now int) bool {
	d := now - base
	if d < 0 {
		d = -d
	}
	// 5%, with three units of slack for the database pool's idle
	// connection readers the load may add; a leaked stream handler would
	// be in the hundreds.
	limit := max(3, base*5/100)
	return d <= limit
}

// idleInTransaction counts backends of the database that are idle inside a
// transaction.
func idleInTransaction(t *testing.T, admin, dsn string) int {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), admin)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(context.Background())
	var n int
	if err := conn.QueryRow(context.Background(),
		`SELECT count(*) FROM pg_stat_activity WHERE datname = $1 AND state = 'idle in transaction'`,
		newsys.DBName(dsn)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// adminForTest is the PG admin DSN the gated load tests use.
func adminForTest(t *testing.T) string {
	t.Helper()
	dsn, err := newsys.AdminDSNFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}

// canonicalFrame drops the per-connection wall-clock timestamp: the same
// event replayed to a later reader carries a later one.
func canonicalFrame(ev string) string {
	var m map[string]any
	if json.Unmarshal([]byte(ev), &m) != nil {
		return ev
	}
	delete(m, "timestamp")
	raw, err := json.Marshal(m)
	if err != nil {
		return ev
	}
	return string(raw)
}

// The fanout delivery line is the plan's 2 s, and an explicit override
// replaces it for a loaded host.
func TestFanoutDeliveryBudget(t *testing.T) {
	t.Setenv("DIFFTEST_FANOUT_DELIVERY_BUDGET", "")
	if got := fanoutDeliveryBudget(); got != 2*time.Second {
		t.Fatalf("default budget %s, want 2s", got)
	}
	t.Setenv("DIFFTEST_FANOUT_DELIVERY_BUDGET", "5s")
	if got := fanoutDeliveryBudget(); got != 5*time.Second {
		t.Fatalf("override budget %s, want 5s", got)
	}
	t.Setenv("DIFFTEST_FANOUT_DELIVERY_BUDGET", "not a duration")
	if got := fanoutDeliveryBudget(); got != 2*time.Second {
		t.Fatalf("bad override budget %s, want the 2s default", got)
	}
}

// firstFrameDiff is the first index at which a and b differ, with both
// frames there, or -1 when one is a prefix of the other and neither differs.
func firstFrameDiff(a, b []string) (int, string, string) {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i, a[i], b[i]
		}
	}
	if len(a) != len(b) {
		i := min(len(a), len(b))
		var af, bf string
		if i < len(a) {
			af = a[i]
		}
		if i < len(b) {
			bf = b[i]
		}
		return i, af, bf
	}
	return -1, "", ""
}
