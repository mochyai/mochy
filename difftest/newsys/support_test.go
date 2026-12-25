package newsys

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/difftest/fakeup"
)

// testSrc is the mochy module the tests run; testCache holds its binaries.
func testSrc(t *testing.T) string {
	t.Helper()
	src := os.Getenv("DIFFTEST_NEW_SRC")
	if src == "" {
		src = filepath.Join("..", "..")
	}
	abs, err := filepath.Abs(src)
	if err != nil {
		t.Fatal(err)
	}
	return abs
}

func testCache(t *testing.T) string {
	t.Helper()
	cache, err := filepath.Abs(filepath.Join("..", ".cache"))
	if err != nil {
		t.Fatal(err)
	}
	return cache
}

// buildTest runs the new-server build the harness uses (race on) if needed.
func buildTest(t *testing.T) Binary {
	t.Helper()
	b, err := Build(testSrc(t), testCache(t))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// buildTestPlain builds the server without the race detector, for tests
// whose timing feeds a metric.
func buildTestPlain(t *testing.T) Binary {
	t.Helper()
	b, err := BuildPlain(testSrc(t), testCache(t))
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// startTestServer starts one new server on dsn against up, with pprof for
// the counters these tests read, and kills it when the test ends.
func startTestServer(t *testing.T, bin, dsn, upstream string) *server {
	t.Helper()
	dir := t.TempDir()
	deploy, err := writeDeploy(dir, upstream, true)
	if err != nil {
		t.Fatal(err)
	}
	pprof, err := freeAddr()
	if err != nil {
		t.Fatal(err)
	}
	s, err := startServer(context.Background(), bin, dir, dsn, []string{"--deploy-config", deploy, "--pprof-addr", pprof})
	if err != nil {
		t.Fatal(err)
	}
	s.pprof = pprof
	t.Cleanup(func() { s.stopAndCheck(t) })
	return s
}

// stopAndCheck kills the server and fails t if its log holds a race
// detector report, so every test that starts one observes the -race rule.
func (s *server) stopAndCheck(t *testing.T) {
	t.Helper()
	s.kill()
	if err := s.raceReport(); err != nil {
		t.Error(err)
	}
}

func freeAddr() (string, error) {
	ln, err := (&net.ListenConfig{}).Listen(context.Background(), "tcp", "127.0.0.1:0")
	if err != nil {
		return "", err
	}
	defer ln.Close()
	return ln.Addr().String(), nil
}

// sendChat admits one native chat turn and reads its SSE stream to
// RUN_FINISHED, returning the branch id and whether the run started.
func sendChat(ctx context.Context, s *server, branch string, body map[string]any) (session string, started bool, err error) {
	raw, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	path := "/trees"
	if branch != "" {
		path = "/branches/" + branch + "/messages"
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, s.base()+path, bytes.NewReader(raw))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+s.token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", false, err
	}
	admitRaw, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted {
		return "", false, fmt.Errorf("admit %s: status %d %s", path, resp.StatusCode, strings.TrimSpace(string(admitRaw)))
	}
	var admitted struct {
		Run    string `json:"run"`
		Branch string `json:"branch"`
		Queued bool   `json:"queued"`
	}
	if err := json.Unmarshal(admitRaw, &admitted); err != nil || admitted.Branch == "" || admitted.Run == "" || admitted.Queued {
		return "", false, fmt.Errorf("admit %s: unexpected body %s", path, strings.TrimSpace(string(admitRaw)))
	}
	session = admitted.Branch

	streamReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.base()+"/branches/"+admitted.Branch+"/events?run="+admitted.Run, nil)
	streamReq.Header.Set("Accept", "text/event-stream")
	streamReq.Header.Set("Authorization", "Bearer "+s.token)
	streamResp, err := http.DefaultClient.Do(streamReq)
	if err != nil {
		return session, false, err
	}
	defer streamResp.Body.Close()
	if streamResp.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, streamResp.Body)
		return session, false, fmt.Errorf("events: status %d", streamResp.StatusCode)
	}
	sc := bufio.NewScanner(streamResp.Body)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		var ev struct {
			Type      string `json:"type"`
			SessionID string `json:"sessionId"`
			Code      string `json:"code"`
		}
		if json.Unmarshal([]byte(strings.TrimSpace(strings.TrimPrefix(line, "data:"))), &ev) != nil {
			continue
		}
		switch ev.Type {
		case "RUN_STARTED":
			started = true
			if ev.SessionID != "" {
				session = ev.SessionID
			}
		case "RUN_FINISHED":
			return session, started, nil
		case "RUN_ERROR":
			return session, started, fmt.Errorf("chat: run error %s", ev.Code)
		}
	}
	if err := sc.Err(); err != nil {
		return session, started, err
	}
	return session, started, fmt.Errorf("chat: the stream ended before RUN_FINISHED")
}

// fds is the server process's open file descriptor count.
func fds(pid int) (int, error) {
	if entries, err := os.ReadDir(fmt.Sprintf("/proc/%d/fd", pid)); err == nil {
		return len(entries), nil
	}
	out, err := exec.Command("lsof", "-p", strconv.Itoa(pid), "-Fn").Output()
	if err != nil {
		return 0, err
	}
	n := 0
	for _, line := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(line, "f") {
			n++
		}
	}
	return n, nil
}

// rssMiB is the server process's resident memory, from ps.
func rssMiB(pid int) (float64, error) {
	out, err := exec.Command("ps", "-o", "rss=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, err
	}
	kib, err := strconv.ParseFloat(strings.TrimSpace(string(out)), 64)
	if err != nil {
		return 0, err
	}
	return kib / 1024, nil
}

// pgConnections is how many backends are attached to the database dsn
// names, read through the admin connection.
func pgConnections(ctx context.Context, admin, dsn string) (int, error) {
	db := DBName(dsn)
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		return 0, err
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity WHERE datname = $1`, db).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// pendingInbox is how many inbox items are still waiting in dsn's database.
// The new server keeps them in inbox_items; an item is done once ended_at is stamped,
// whether it was delivered or withdrawn.
func pendingInbox(ctx context.Context, dsn string) (int, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return 0, err
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM inbox_items WHERE ended_at IS NULL`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// within says whether now came back to base: no more than 5% above it, with
// a floor of one unit, since an integer counter of a few connections cannot
// differ by less. Below base is fine: a leak is growth, and the pools close
// idle connections and their descriptors during a long soak.
func within(base, now int) bool {
	d := now - base
	limit := base * 5 / 100
	if limit < 1 {
		limit = 1
	}
	return d <= limit
}

// newUpstream starts the scripted model and stops it with the test.
func newUpstream(t *testing.T) *fakeup.Server {
	t.Helper()
	up, err := fakeup.Start("difftest-model")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(up.Close)
	return up
}

// createDB makes a fresh database for a test and drops it after.
func createDB(t *testing.T, admin, name string) string {
	t.Helper()
	dsn, drop, err := CreateDB(context.Background(), admin, name)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = drop(context.Background()) })
	return dsn
}

func adminDSN(t *testing.T) string {
	t.Helper()
	dsn, err := AdminDSNFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return dsn
}
