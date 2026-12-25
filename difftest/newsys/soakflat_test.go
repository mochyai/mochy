package newsys

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/difftest/fakeup"
	"github.com/mochyai/difftest/pgwire"
)

var soakFlatFlag = flag.Bool("soakflat", false, "run the back-to-back statement-flatness soak (make soak)")

const (
	// soakFlatTurns is how many turns one branch sends back to back: enough
	// that a per-turn write that was never retired shows as a rising line.
	soakFlatTurns = 500
	// soakFlatWindow is how many turns one soak reading covers.
	soakFlatWindow = 50
	// soakFlatPairTurns is how many turns one paired reading covers: the
	// deep branch and a fresh one alternate blocks of this length, so both
	// see the host's load in the same minutes.
	soakFlatPairTurns = 10
	// soakFlatPairs is how many paired readings each branch contributes;
	// their differences are read by median, so one block's stray batching
	// cannot decide the check.
	soakFlatPairs = 5
	// soakFlatHistoryReads is how many times a turn may read its branch's
	// log, the median over the paired blocks. An attempt folds the history
	// once and the reminder folds the nodes it already read; a
	// reintroduced duplicate read doubles the rate (1.0 on the fixed tree,
	// 2.0 with the duplicate). The bound allows a retried attempt without
	// hiding a second full read.
	soakFlatHistoryReads = 1.5
	// soakFlatReplayBudget is how many statements a turn the deep branch
	// may sit above the fresh one, the median of the paired readings. A
	// turn replays the branch's whole history for the model request, and
	// PostgreSQL's 50 ms flush splits a longer turn's writes by timing, so
	// this difference ranged 1.8-5.7 a turn on the fixed tree across runs.
	// It is a coarse guard against a per-turn query or sweep that grew
	// with history, which would add far more; the duplicate history read
	// is bounded directly by soakFlatHistoryReads, because both branches
	// make it and the paired difference cancels it.
	soakFlatReplayBudget = 7.5
)

// soakFlatTurnsFromEnv reads DIFFTEST_SOAK_TURNS (default 500); a smoke run
// uses a few dozen.
func soakFlatTurnsFromEnv() int {
	if n, err := strconv.Atoi(os.Getenv("DIFFTEST_SOAK_TURNS")); err == nil && n > 0 {
		return n
	}
	return soakFlatTurns
}

// flatWindow is how many turns one reading covers: the full 50 when there
// are enough turns, fewer for a smoke run so it still has two windows.
func flatWindow(turns int) int {
	w := min(soakFlatWindow, turns/2)
	return max(w, 1)
}

// TestBackToBackTurnsKeepStatementsFlat sends the configured turns on one
// branch with a tool round each, back to back, and reads the statements the
// server asked the database for on the wire (pgwire) in windows of
// flatWindow turns. It then reads the soaked branch and a fresh one in
// alternating blocks: each may read its branch log at most
// soakFlatHistoryReads times a turn, so a duplicate fold of the history
// the attempt already read fails, and the deep branch's total statements a
// turn may not sit more than soakFlatReplayBudget above the fresh one.
// That paired difference is a coarse guard; PostgreSQL flushes streams
// every 50 ms and a longer turn is split into more flush statements, so it
// cannot separate the duplicate read, which both branches make. Total
// statements per turn cannot be flat either: the scripted upstream never
// overflows, so nothing compacts and a longer turn keeps more flush
// statements. The old system has the same shape: it reads the whole
// message chain every turn and coalesces event writes every 100 ms. The
// paired contrast holds the host's load and the history size apart. No live
// execution, pending inbox item or unretired work row may have grown from
// the first window to the last. Only make soak runs it, behind -soakflat;
// DIFFTEST_SOAK_TURNS makes a short smoke, the full form is 500 turns.
func TestBackToBackTurnsKeepStatementsFlat(t *testing.T) {
	if !*soakFlatFlag {
		t.Skip("back-to-back soak: run with -soakflat (make soak)")
	}
	admin := adminDSN(t)
	// The statements line counts the batcher's real-time flushes, so this
	// soak's server runs without the race detector: race instrumentation
	// stretches the CPU-bound history replay several times over, and a
	// longer turn is split into more flushes and so more statements. Every
	// other newsys test, the leak soak included, keeps the race build.
	bin := buildTestPlain(t)
	up := newUpstream(t)
	dsn := createDB(t, admin, "soakflat")
	target, err := pgwire.Target(dsn)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := pgwire.Listen(target)
	if err != nil {
		t.Fatal(err)
	}
	defer wire.Close()
	via, err := wire.Via(dsn)
	if err != nil {
		t.Fatal(err)
	}
	s := startTestServer(t, bin.Server, via, up.URL())
	ctx := context.Background()

	turns := soakFlatTurnsFromEnv()
	window := flatWindow(turns)
	const lane = "flat"
	up.Push(lane, flatReplies(turns)...)

	session := ""
	var perTurn []float64
	var base, last flatQueue
	for start := 0; start < turns; start += window {
		end := min(start+window, turns)
		before := wire.Counts()
		for i := start; i < end; i++ {
			token := fmt.Sprintf("t%d", i)
			body := flatChat(fmt.Sprintf("soakflat-%d", i), lane, token)
			next, started, err := sendChat(ctx, s, session, body)
			if err != nil {
				t.Fatalf("turn %d: %v", i, err)
			}
			if !started {
				t.Fatalf("turn %d: the run never started", i)
			}
			session = next
		}
		if !settleWire(wire, 500*time.Millisecond, 15*time.Second) {
			t.Fatalf("turns %d-%d: the database never went quiet", start, end)
		}
		after := wire.Counts()
		perTurn = append(perTurn, float64(after.Statements-before.Statements)/float64(end-start))
		if start == 0 {
			base = flatQueues(t, dsn)
		}
		last = flatQueues(t, dsn)
	}

	t.Logf("statements per turn by window: %v", perTurn)
	t.Logf("live executions %d -> %d, pending inbox %d -> %d, unretired work rows %d -> %d",
		base.live, last.live, base.inbox, last.inbox, base.work, last.work)
	block := min(soakFlatPairTurns, max(1, turns/4))
	deepReads, freshReads, diff := replay(t, ctx, s, up, wire, session, lane, block, soakFlatPairs)
	t.Logf("branch-log reads a turn: deep %.2f, fresh %.2f (history budget %.1f); deep minus fresh %+.2f statements a turn (replay budget %.1f)",
		deepReads, freshReads, soakFlatHistoryReads, diff, soakFlatReplayBudget)
	for _, c := range []struct {
		name  string
		reads float64
	}{{"deep", deepReads}, {"fresh", freshReads}} {
		if p := historyProblem(c.name, c.reads, soakFlatHistoryReads); p != "" {
			t.Error(p)
		}
	}
	if p := replayProblem(diff, soakFlatReplayBudget); p != "" {
		t.Error(p)
	}
	for _, c := range []struct {
		name      string
		base, now int
	}{
		{"live executions", base.live, last.live},
		{"pending inbox items", base.inbox, last.inbox},
		{"unretired work rows", base.work, last.work},
	} {
		if p := growthProblem(c.name, c.base, c.now); p != "" {
			t.Error(p)
		}
	}
}

// replay reads alternating blocks of turns on the soaked branch and on a
// fresh one, so the host's load stretches both alike, and returns the
// median branch-log reads a turn of each and the median per-turn difference
// in statements between them. load's budget check reads its two arms the
// same way (the median of paired differences).
func replay(t *testing.T, ctx context.Context, s *server, up *fakeup.Server, w *pgwire.Proxy, deep, lane string, block, pairs int) (float64, float64, float64) {
	t.Helper()
	const freshLane = "flat-fresh"
	up.Push(lane, flatReplies(pairs*block)...)
	up.Push(freshLane, flatReplies(pairs*block+1)...)
	fresh := ""
	if next, started, err := sendChat(ctx, s, "", flatChat("soakflat-fresh-warm", freshLane, "fw")); err != nil || !started {
		t.Fatalf("fresh warm turn: started=%v err=%v", started, err)
	} else {
		fresh = next
	}
	deeps := make([]float64, 0, pairs)
	freshs := make([]float64, 0, pairs)
	diffs := make([]float64, 0, pairs)
	for r := 0; r < pairs; r++ {
		d, nd := blockTurns(t, ctx, s, w, deep, lane, "pd", r*block, block)
		c, nf := blockTurns(t, ctx, s, w, fresh, freshLane, "pc", r*block, block)
		deep, fresh = nd, nf
		deeps = append(deeps, d)
		freshs = append(freshs, c)
		diffs = append(diffs, d-c)
	}
	return median(deeps), median(freshs), median(diffs)
}

func median(xs []float64) float64 {
	slices.Sort(xs)
	return xs[len(xs)/2]
}

// blockTurns sends n turns on session and returns the branch-log reads a
// turn they asked for and the session after them, once the database is
// quiet.
func blockTurns(t *testing.T, ctx context.Context, s *server, w *pgwire.Proxy, session, lane, prefix string, base, n int) (float64, string) {
	t.Helper()
	before := w.Counts()
	for i := 0; i < n; i++ {
		next, started, err := sendChat(ctx, s, session, flatChat(fmt.Sprintf("soakflat-%s-%d", prefix, base+i), lane, fmt.Sprintf("%s%d", prefix, base+i)))
		if err != nil {
			t.Fatalf("%s turn %d: %v", prefix, base+i, err)
		}
		if !started {
			t.Fatalf("%s turn %d: the run never started", prefix, base+i)
		}
		session = next
	}
	if !settleWire(w, 500*time.Millisecond, 15*time.Second) {
		t.Fatalf("%s turns %d-%d: the database never went quiet", prefix, base, base+n)
	}
	after := w.Counts()
	reads := float64(historyReads(after)-historyReads(before)) / float64(n)
	statements := float64(after.Statements-before.Statements) / float64(n)
	t.Logf("%s %d-%d: branch-log reads/turn %.2f, statements/turn %.2f", prefix, base, base+n, reads, statements)
	return reads, session
}

// historyReads is the statements a count holds that read the branch log.
func historyReads(c pgwire.Counts) int64 {
	var n int64
	for q, v := range c.ByQuery {
		if strings.Contains(q, "FROM conv_log l") {
			n += v
		}
	}
	return n
}

// historyProblem is what a branch's history-read rate breaks: one fold a
// turn, a retry allowed, a second full read not. Below one, the gate no
// longer recognizes the branch-log query and must not pass silently.
func historyProblem(branch string, reads, budget float64) string {
	switch {
	case reads > budget:
		return fmt.Sprintf("the %s branch read its history %.1f times a turn, over the %.1f budget", branch, reads, budget)
	case reads < 1:
		return fmt.Sprintf("the %s branch read its history %.1f times a turn; the gate no longer recognizes the branch-log query", branch, reads)
	}
	return ""
}

// replayProblem is what a paired reading breaks: the deep branch may not
// sit more than budget statements a turn above the fresh one.
func replayProblem(diff, budget float64) string {
	if diff > budget {
		return fmt.Sprintf("statements per turn on the deep branch sat %+.1f above a fresh branch read beside it, over the %.1f replay budget", diff, budget)
	}
	return ""
}

// growthProblem is what a live row grown past its first-window count
// breaks: a soak may not leave more behind than it started with.
func growthProblem(name string, base, now int) string {
	if now > base {
		return fmt.Sprintf("%s grew from %d to %d", name, base, now)
	}
	return ""
}

// flatChat is one agent-mode turn on the soak's branch: the lane travels in
// the text so every request of the branch finds its replies, and a tool
// round runs before the text.
func flatChat(key, lane, token string) map[string]any {
	return map[string]any{
		"key":     key,
		"message": map[string]any{"content": "turn " + token + " " + fakeup.Marker(lane)},
		"agent": map[string]any{
			"model": testModel,
			"inline": map[string]any{
				"instructions": "",
				"tools":        []string{"runner"},
				"skills":       []string{},
			},
		},
	}
}

// flatReplies scripts every turn as a update_plan round and its answer. No
// turn touches the computer: the tool round is the runner group's, which
// the server offers without one.
func flatReplies(turns int) []fakeup.Reply {
	args, _ := json.Marshal(map[string]any{"todos": []any{map[string]any{
		"content": "step", "activeForm": "doing", "status": "in_progress"}}})
	out := make([]fakeup.Reply, 0, turns*2)
	for i := range turns {
		out = append(out,
			fakeup.Reply{Calls: []fakeup.Call{{Name: "update_plan", Args: string(args)}}},
			fakeup.Reply{Text: fmt.Sprintf("answer turn %d", i)})
	}
	return out
}

// flatQueue is what a soak may not let grow: executions still live, inbox
// items still pending, and work rows not yet retired (ended_at null).
type flatQueue struct{ live, inbox, work int }

func flatQueues(t *testing.T, dsn string) flatQueue {
	t.Helper()
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close(ctx)
	var q flatQueue
	for _, c := range []struct {
		name string
		into *int
		sql  string
	}{
		{"live executions", &q.live, `SELECT count(*) FROM execution_executions WHERE ended_at IS NULL`},
		{"pending inbox", &q.inbox, `SELECT count(*) FROM inbox_items WHERE ended_at IS NULL`},
		{"unretired work", &q.work, `SELECT count(*) FROM work_items WHERE ended_at IS NULL`},
	} {
		if err := conn.QueryRow(ctx, c.sql).Scan(c.into); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
	}
	return q
}

// settleWire waits until no round trip has passed for quiet, so a turn's
// tail is in the next reading, and reports false when limit passed first.
func settleWire(w *pgwire.Proxy, quiet, limit time.Duration) bool {
	tick := quiet / 10
	c := w.Counts()
	since, deadline := time.Now(), time.Now().Add(limit)
	for time.Since(since) < quiet {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(tick)
		if n := w.Counts(); n.RoundTrips != c.RoundTrips {
			c, since = n, time.Now()
		}
	}
	return true
}
