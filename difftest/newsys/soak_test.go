package newsys

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/difftest/fakeup"
)

var soakFlag = flag.Bool("soak", false, "run the 30-minute leak soak (make soak)")
var manyFlag = flag.Bool("many", false, "run 200 background commands over 20 branches (make load-many)")

const (
	// soakSessions is how many conversations the soak keeps open.
	soakSessions = 8
	// soakRSSSlopeMiBPerMin is the acceptance line for resident memory: a
	// process leaking its way up over the soak is a failure; a stable one
	// stays well under it.
	soakRSSSlopeMiBPerMin = 2.0
)

// soakMinutes reads DIFFTEST_SOAK_MINUTES (default 30); the smoke run uses 1.
func soakMinutes() int {
	if n, err := strconv.Atoi(os.Getenv("DIFFTEST_SOAK_MINUTES")); err == nil && n > 0 {
		return n
	}
	return 30
}

// TestSoak keeps one instance and eight conversations going for the
// configured time, one background command a minute, then checks that every
// count came back to its baseline: goroutines, file descriptors, PostgreSQL
// connections, pending inbox rows and the client's spools, each within 5%
// (with a floor of one unit), and that resident memory did not climb.
// Delivered inbox rows stay by design; what must be zero again is the
// pending queue.
// It is a soak, not a check: only make soak runs it.
func TestSoak(t *testing.T) {
	if !*soakFlag {
		t.Skip("soak: run with -soak (make soak)")
	}
	minutes := soakMinutes()
	admin := adminDSN(t)
	bin := buildTest(t)
	up := newUpstream(t)
	dsn := createDB(t, admin, "soak")
	s := startTestServer(t, bin.Server, dsn, up.URL())
	ctx := context.Background()
	home := t.TempDir()
	comp, err := pairComputer(ctx, s, bin.Mochy, home)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(comp.stop)
	waitOnline(t, s, 30*time.Second)

	// Each turn has a lane of its own: the upstream answers a lane strictly
	// in order, so the spare replies a turn leaves unused would otherwise
	// answer the next turn of that session and end it before its command.
	turns := (minutes + soakSessions - 1) / soakSessions
	for c := range soakSessions {
		for k := range turns {
			up.Push(soakLane(c, k), soakReplies(c, k, comp.id)...)
		}
	}
	// One command a minute from a session in turn; the reply carries a
	// marker every request of that session repeats.
	sessions := make([]string, soakSessions)
	run := func(minute int, rss *[]float64) {
		c := minute % soakSessions
		// The held last call keeps the run open while the command ends, so
		// its notice is pending when the run closes and a wake delivers it.
		gate := fmt.Sprintf("soak-g%d-%d", c, minute/soakSessions)
		done := make(chan error, 1)
		var session string
		go func() {
			var started bool
			var err error
			session, started, err = sendChat(ctx, s, sessions[c], soakChat(fmt.Sprintf("soak-%d", minute), soakLane(c, minute/soakSessions), comp.id))
			if err == nil && !started {
				err = fmt.Errorf("run never started")
			}
			done <- err
		}()
		ch, err := up.Reached(gate)
		if err != nil {
			t.Fatal(err)
		}
		select {
		case <-ch:
		case <-time.After(30 * time.Second):
			t.Fatalf("minute %d: the last call never reached gate %s", minute, gate)
		}
		time.Sleep(5 * time.Second) // the command ends and the client reports it, so its notice is queued before the run closes
		if err := up.Release(gate); err != nil {
			t.Fatal(err)
		}
		if err := <-done; err != nil {
			t.Fatalf("minute %d: chat: %v", minute, err)
		}
		sessions[c] = session
		if v, err := rssMiB(s.cmd.Process.Pid); err == nil {
			*rss = append(*rss, v)
		}
	}

	// The first turn faults in the race runtime, the model path, its
	// upstream connection and the pools. Take the baseline after it: a
	// steady-state connection opened later is not growth, and the rest of
	// the run measures what the soak added on top.
	time.Sleep(5 * time.Second) // let the pair's own work settle
	var rss []float64
	run(0, &rss)
	waitIdle(t, s, dsn, comp, 2*time.Minute)
	base := soakCounts(t, s, admin, dsn, comp)
	if v, err := rssMiB(s.cmd.Process.Pid); err == nil {
		rss = append(rss, v)
	}
	for minute := 1; minute < minutes; minute++ {
		time.Sleep(time.Minute)
		run(minute, &rss)
	}
	waitIdle(t, s, dsn, comp, 2*time.Minute)
	time.Sleep(2 * time.Second) // let the last wake run unwind
	now := soakCounts(t, s, admin, dsn, comp)

	slope := 0.0
	// The first minute faults in the race runtime, the model path and the
	// pools; a sustained leak is read from the samples after it, and a
	// smoke with fewer than three samples reports without asserting.
	sustained := len(rss) >= 3
	if sustained {
		xs := rss[1:]
		slope = (xs[len(xs)-1] - xs[0]) / float64(len(xs)-1)
	}
	t.Logf("soak %d min: goroutines %d -> %d, fds %d -> %d, pg connections %d -> %d, pending inbox %d -> %d, spools %d -> %d, RSS %.1f -> %.1f MiB (%.2f MiB/min)",
		minutes, base.goroutines, now.goroutines, base.fds, now.fds, base.pg, now.pg,
		base.inbox, now.inbox, base.spools, now.spools, base.rss, now.rss, slope)
	for _, c := range []struct {
		name          string
		base, now, ok int
	}{
		{"goroutines", base.goroutines, now.goroutines, btoi(within(base.goroutines, now.goroutines))},
		{"file descriptors", base.fds, now.fds, btoi(within(base.fds, now.fds))},
		{"PG connections", base.pg, now.pg, btoi(within(base.pg, now.pg))},
		{"pending inbox", base.inbox, now.inbox, btoi(within(base.inbox, now.inbox))},
		{"spools", base.spools, now.spools, btoi(within(base.spools, now.spools))},
	} {
		if c.ok == 0 {
			t.Errorf("%s grew past its baseline: %d -> %d", c.name, c.base, c.now)
		}
	}
	if slope > soakRSSSlopeMiBPerMin {
		t.Errorf("resident memory climbed %.2f MiB/min, over the %.1f MiB/min line", slope, soakRSSSlopeMiBPerMin)
	}
}

type counts struct {
	goroutines, fds, pg, inbox, spools int
	rss                                float64
}

func soakCounts(t *testing.T, s *server, admin, dsn string, comp *computer) counts {
	t.Helper()
	var c counts
	var err error
	if c.goroutines, err = Goroutines(s.pprof); err != nil {
		t.Fatal(err)
	}
	if c.fds, err = fds(s.cmd.Process.Pid); err != nil {
		t.Fatal(err)
	}
	if c.pg, err = pgConnections(context.Background(), admin, dsn); err != nil {
		t.Fatal(err)
	}
	if c.inbox, err = pendingInbox(context.Background(), dsn); err != nil {
		t.Fatal(err)
	}
	c.spools = comp.fact("spools", "").(int)
	c.rss, _ = rssMiB(s.cmd.Process.Pid)
	return c
}

// waitIdle waits until nothing is queued or running: no pending inbox row
// and no spooled command, twice in a row a second apart, so a wake run still
// starting up is not taken for idle.
func waitIdle(t *testing.T, s *server, dsn string, comp *computer, timeout time.Duration) {
	t.Helper()
	if v, err := strconv.Atoi(os.Getenv("DIFFTEST_SOAK_IDLE_SECONDS")); err == nil && v > 0 {
		timeout = time.Duration(v) * time.Second
	}
	deadline := time.Now().Add(timeout)
	quiet := 0
	for {
		inbox, err := pendingInbox(context.Background(), dsn)
		live, lerr := liveExecutions(context.Background(), dsn)
		if err == nil && lerr == nil && inbox == 0 && live == 0 && comp.fact("spools", "").(int) == 0 {
			if quiet++; quiet == 2 {
				return
			}
		} else {
			quiet = 0
		}
		if time.Now().After(deadline) {
			dumpQueue(t, dsn)
			t.Fatalf("not idle after %s: %d pending inbox, %d live executions, %v spools", timeout, inbox, live, comp.fact("spools", ""))
		}
		time.Sleep(time.Second)
	}
}

// liveExecutions is how many executions have not ended. A run's tail may
// still hold a transaction after the inbox and spools are empty, so idle
// waits for these too.
func liveExecutions(ctx context.Context, dsn string) (int, error) {
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return 0, err
	}
	defer conn.Close(ctx)
	var n int
	if err := conn.QueryRow(ctx, `SELECT count(*) FROM execution_executions WHERE ended_at IS NULL`).Scan(&n); err != nil {
		return 0, err
	}
	return n, nil
}

// dumpQueue logs the inbox rows and background executions a stuck soak
// left, so a pending notice can be told from anything else.
func dumpQueue(t *testing.T, dsn string) {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Logf("queue: %v", err)
		return
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT kind, mode, state, claimed_by, ended_at IS NOT NULL, content FROM inbox_items ORDER BY seq`)
	if err == nil {
		for rows.Next() {
			var kind, mode, state, claimed, content string
			var ended bool
			if rows.Scan(&kind, &mode, &state, &claimed, &ended, &content) == nil {
				t.Logf("inbox: kind=%s mode=%s state=%s claimed=%q ended=%v content=%.160s", kind, mode, state, claimed, ended, content)
			}
		}
		rows.Close()
	}
	rows, err = conn.Query(ctx, `SELECT tool, state, delivery, ended_at IS NOT NULL FROM execution_executions ORDER BY started_at`)
	if err == nil {
		for rows.Next() {
			var tool, state, delivery string
			var ended bool
			if rows.Scan(&tool, &state, &delivery, &ended) == nil {
				t.Logf("exec: tool=%s state=%s delivery=%s ended=%v", tool, state, delivery, ended)
			}
		}
		rows.Close()
	}
}

// waitOnline waits until the server lists the paired computer as online.
func waitOnline(t *testing.T, s *server, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodGet, s.base()+"/machines", nil)
		req.Header.Set("Authorization", "Bearer "+s.token)
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			raw, _ := io.ReadAll(resp.Body)
			resp.Body.Close()
			var doc struct {
				Machines []struct {
					Online bool `json:"online"`
				} `json:"machines"`
			}
			if json.Unmarshal(raw, &doc) == nil {
				for _, m := range doc.Machines {
					if m.Online {
						return
					}
				}
			}
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatal("the computer never came online")
}

// soakChat is an agent-mode turn that mounts the computer and offers its
// tools; lane travels in the text, so every request of the session finds
// its replies.
func soakChat(key, lane, machine string) map[string]any {
	return map[string]any{
		"key":     key,
		"message": map[string]any{"content": "soak " + lane + " " + fakeup.Marker(lane)},
		"agent": map[string]any{
			"model": testModel,
			"inline": map[string]any{
				"instructions": "",
				"tools":        []string{"runner", "agent"},
				"skills":       []string{},
			},
		},
		"mount": machine,
	}
}

// soakLane is the upstream lane of session c's turn k.
func soakLane(c, k int) string { return fmt.Sprintf("soak%d-%d", c, k) }

// soakReplies scripts session c's turn k: focus the computer, yield to a
// one-second background command, hold the answer until the command ends and
// its notice is pending, then answer the wake that delivers it. The command
// is short, so it is reaped before the next minute and the spools return to
// zero.
func soakReplies(c, k int, machine string) []fakeup.Reply {
	use, _ := json.Marshal(map[string]any{"environment_id": machine})
	exec, _ := json.Marshal(map[string]any{"cmd": "sleep 1", "shell": "/bin/sh", "yield_time_ms": 250})
	out := []fakeup.Reply{
		{Calls: []fakeup.Call{{Name: "use_environment", Args: string(use)}}},
		{Calls: []fakeup.Call{{Name: "exec_command", Args: string(exec)}}},
		{Text: "soak turn done", Gate: fmt.Sprintf("soak-g%d-%d", c, k)},
		{Text: "soak command finished"},
	}
	// Room for a wake that answers the notice and for a late call: a lane
	// that runs dry would leave its item pending. The turn's own lane, so
	// spares left over never reach the next turn.
	for range 4 {
		out = append(out, fakeup.Reply{Text: "soak spare"})
	}
	return out
}

func btoi(b bool) int {
	if b {
		return 1
	}
	return 0
}
