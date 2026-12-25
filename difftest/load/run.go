package load

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mochyai/difftest/fakeup"
	"github.com/mochyai/difftest/newsys"
	"github.com/mochyai/difftest/pgwire"
)

// System is one backend to put under load.
type System struct {
	Name  string
	Bin   string
	Start func(bin, dir, dsn, upstream string) (*proc, error)
	// Pair, when a workload sets Computer, pairs a computer with the
	// started server and returns its id and how to stop it.
	Pair func(ctx context.Context, p *proc, dir string) (id string, stop func(), err error)
}

// Config is what every run shares.
type Config struct {
	AdminDSN       string
	WorkDir        string // per-run dirs and server logs go under it
	ActivityWindow time.Duration
	Keep           bool // keep each run's database (DIFFTEST_KEEP=1) for a closer look
	// Count puts the counting proxy (pgwire) between the server and the
	// database (DIFFTEST_STMTS=1). Every round trip then takes one more
	// loopback hop, so latencies of a counting run are not compared.
	Count bool
	Log   func(format string, args ...any)
}

// Raw is what one run measured, before the metrics are taken.
type Raw struct {
	Results []Result
	Model   map[[2]int]time.Duration // paced model time per (conv, turn)
	// Actual is the model time the fake upstream really took per (conv,
	// turn): each reply from reading the request to its last chunk sent.
	// Its excess over Model is the pacing timer's, not the server's.
	Actual  map[[2]int]time.Duration
	Delays  []time.Duration // RUN_FINISHED to the list settling
	Missing int             // finished turns the list never showed settled
	Wall    time.Duration   // the measured phase
	DB      DBStats
	Idle    DBStats // the 5 s after the measured phase, nothing sent
	// Wire is what the server asked the database for the measured turns,
	// counted by the proxy: from the first turn sent until the wire went
	// quiet after the last one finished (settle); nil unless Config.Count.
	Wire *pgwire.Counts
	// Unsettled is set when the wire never went quiet within settleLimit.
	Unsettled bool
	CPU       time.Duration // the measured phase, from ps
	Life      Usage         // the whole process, from rusage
	Frames    int           // activity frames read during the run
	// Reconnects counts activity streams the server ended during the run.
	Reconnects int
	LogPath    string
	Database   string
	// Upstream checks the workload ran as planned: model calls expected and
	// made on the measured lanes, and one tool result as the model saw it.
	Expected, Called int
	ToolResult       string
}

// Run measures sys once with w on a fresh database and upstream.
func Run(ctx context.Context, cfg Config, sys System, w Workload, tag string) (Raw, error) {
	up, err := fakeup.Start(model)
	if err != nil {
		return Raw{}, err
	}
	defer up.Close()
	raw := Raw{Model: map[[2]int]time.Duration{}, Actual: map[[2]int]time.Duration{}}
	dsn, drop, err := newsys.CreateDB(ctx, cfg.AdminDSN, "load_"+tag)
	if err != nil {
		return Raw{}, err
	}
	if cfg.Keep {
		cfg.Log("%s: kept database %s", tag, dsn)
	} else {
		defer func() { _ = drop(context.Background()) }()
	}
	raw.Database = dsn
	dir := filepath.Join(cfg.WorkDir, tag)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return raw, err
	}
	serverDSN, wire := dsn, (*pgwire.Proxy)(nil)
	if cfg.Count {
		if wire, serverDSN, err = proxy(dsn); err != nil {
			return raw, err
		}
		defer wire.Close()
	}
	p, err := sys.Start(sys.Bin, dir, serverDSN, up.URL())
	if err != nil {
		return raw, err
	}
	raw.LogPath = p.log
	machine := ""
	if w.Computer {
		if sys.Pair == nil {
			_, _ = p.stop(10 * time.Second)
			return raw, fmt.Errorf("load: the computer workload needs a system that pairs a computer")
		}
		id, stop, err := sys.Pair(ctx, p, dir)
		if err != nil {
			_, _ = p.stop(10 * time.Second)
			return raw, fmt.Errorf("load: pair computer: %w", err)
		}
		defer stop()
		machine = id
	}
	warm, sched := w.Warmup(), w.Schedule(machine)
	up.Push(warm.Lane, warm.Replies...)
	for _, conv := range sched {
		for _, t := range conv {
			up.Push(t.Lane, t.Replies...)
			raw.Model[[2]int{t.Conv, t.Index}] = t.ModelTime()
		}
	}
	life, err := measure(ctx, cfg, p, wire, warm, lanes(sched, w.Serial), dsn, &raw)
	raw.Life = life
	upstreamCheck(up, sched, &raw)
	return raw, err
}

// proxy starts a counting proxy to dsn's server and returns the DSN that
// goes through it.
func proxy(dsn string) (*pgwire.Proxy, string, error) {
	target, err := pgwire.Target(dsn)
	if err != nil {
		return nil, "", err
	}
	wire, err := pgwire.Listen(target)
	if err != nil {
		return nil, "", err
	}
	via, err := wire.Via(dsn)
	if err != nil {
		_ = wire.Close()
		return nil, "", err
	}
	return wire, via, nil
}

// measure runs the warm-up and the measured phase, the lanes at once and
// the conversations of each lane in turn, and stops p. wire, when
// set, is counted from the first turn sent until the database work the
// turns caused is done (settle), so a turn's tail is never cut by when
// the last one happened to finish.
func measure(ctx context.Context, cfg Config, p *proc, wire *pgwire.Proxy, warm Turn, lanes [][][]Turn, dsn string, raw *Raw) (Usage, error) {
	act, err := watchActivity(p)
	if err != nil {
		u, _ := p.stop(10 * time.Second)
		return u, err
	}
	defer act.close()
	if r := sendTurn(ctx, p, runID(), "", warm); r.Err != "" {
		u, _ := p.stop(10 * time.Second)
		return u, fmt.Errorf("load: warm-up turn: %s, log %s", r.Err, p.log)
	}
	time.Sleep(3 * time.Second) // let the warm-up's counters reach pg_stat
	before, err := dbStats(ctx, cfg.AdminDSN, dsn)
	if err != nil {
		u, _ := p.stop(10 * time.Second)
		return u, err
	}
	cpu0, _ := cpuNow(p.cmd.Process.Pid)
	frames0, re0 := act.counts()
	var wire0 pgwire.Counts
	if wire != nil {
		wire0 = wire.Counts()
	}
	start := time.Now()
	prof := startProfiles(p)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, lane := range lanes {
		wg.Go(func() {
			for _, conv := range lane {
				results, delays, missing := conversation(ctx, p, act, conv, cfg.ActivityWindow)
				mu.Lock()
				raw.Results = append(raw.Results, results...)
				raw.Delays = append(raw.Delays, delays...)
				raw.Missing += missing
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	raw.Wall = time.Since(start)
	prof.finish(cfg.Log)
	cpu1, _ := cpuNow(p.cmd.Process.Pid)
	frames1, re1 := act.counts()
	raw.CPU, raw.Frames, raw.Reconnects = cpu1-cpu0, frames1-frames0, re1-re0
	if wire != nil {
		c, ok := settle(wire.Counts, settleQuiet, settleLimit)
		d := c.Sub(wire0)
		raw.Wire, raw.Unsettled = &d, !ok
	}
	time.Sleep(3 * time.Second)
	after, err := dbStats(ctx, cfg.AdminDSN, dsn)
	raw.DB = after.Sub(before)
	if err == nil {
		time.Sleep(idleWindow)
		var idle DBStats
		idle, err = dbStats(ctx, cfg.AdminDSN, dsn)
		raw.Idle = idle.Sub(after)
	}
	u, stopErr := p.stop(30 * time.Second)
	if err == nil {
		err = stopErr
	}
	return u, err
}

// lanes are the conversations sched sends at once, each lane's in order:
// one lane per conversation, or all of them in one lane when serial.
func lanes(sched [][]Turn, serial bool) [][][]Turn {
	if serial {
		return [][][]Turn{sched}
	}
	out := make([][][]Turn, len(sched))
	for i, conv := range sched {
		out[i] = [][]Turn{conv}
	}
	return out
}

// idleWindow is how long a run watches the database with nothing sent, to
// tell background writes from per-turn ones.
const idleWindow = 5 * time.Second

// A turn's database work goes on after RUN_FINISHED (its branch's
// run.wake, the list's reads); the wire counts as settled once no round
// trip has passed for settleQuiet, and a run that never settles within
// settleLimit is a Problem. No timed work runs that often: the nearest
// are the minute-spaced purges.
const (
	settleQuiet = time.Second
	settleLimit = 15 * time.Second
)

// settle polls counts until RoundTrips stays the same for quiet and
// returns the last counts; ok is false when limit passed first.
func settle(counts func() pgwire.Counts, quiet, limit time.Duration) (pgwire.Counts, bool) {
	tick := quiet / 10
	c := counts()
	since, deadline := time.Now(), time.Now().Add(limit)
	for time.Since(since) < quiet {
		if time.Now().After(deadline) {
			return c, false
		}
		time.Sleep(tick)
		if n := counts(); n.RoundTrips != c.RoundTrips {
			c, since = n, time.Now()
		}
	}
	return c, true
}

// conversation sends the turns in order; each waits for the previous one
// to show as settled in the list, as a user would before the next message.
func conversation(ctx context.Context, p *proc, act *activity, turns []Turn, window time.Duration) ([]Result, []time.Duration, int) {
	var results []Result
	var delays []time.Duration
	missing, session := 0, ""
	for i, t := range turns {
		r := sendTurn(ctx, p, runID(), session, t)
		results = append(results, r)
		session = r.Session
		if r.Err != "" && session == "" {
			results = append(results, unsent(turns[i+1:])...)
			break
		}
		if r.Err != "" {
			continue
		}
		at, ok := act.settled(r.Session, t.Token, window)
		if !ok {
			missing++
			continue
		}
		delays = append(delays, max(at.Sub(r.Finished), 0))
	}
	return results, delays, missing
}

// unsent are the turns left once a conversation has no session to follow
// up in.
func unsent(rest []Turn) []Result {
	var out []Result
	for _, t := range rest {
		out = append(out, Result{Conv: t.Conv, Index: t.Index, Tool: t.Tool, Err: "skipped"})
	}
	return out
}

func runID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return "load-" + hex.EncodeToString(b[:])
}

func upstreamCheck(up *fakeup.Server, sched [][]Turn, raw *Raw) {
	for _, conv := range sched {
		for _, t := range conv {
			raw.Expected += len(t.Replies)
		}
	}
	byLane := map[string][]fakeup.Request{}
	for _, r := range up.Requests() {
		if r.Lane == "" || r.Lane == "warm" {
			continue
		}
		byLane[r.Lane] = append(byLane[r.Lane], r)
		raw.Called++
		for _, m := range r.Messages {
			if m.Role == "tool" && raw.ToolResult == "" {
				raw.ToolResult = m.Text
			}
		}
	}
	for _, conv := range sched {
		actualModel(conv, byLane, raw.Actual)
	}
}

// actualModel adds each turn's real model time, taking the lane's requests
// in order, as many per turn as it has replies. A lane whose request count
// is off the plan (a run Problem) is left out: its requests cannot be told
// apart by turn.
func actualModel(conv []Turn, byLane map[string][]fakeup.Request, into map[[2]int]time.Duration) {
	if len(conv) == 0 {
		return
	}
	reqs, want := byLane[conv[0].Lane], 0
	for _, t := range conv {
		want += len(t.Replies)
	}
	if len(reqs) != want {
		return
	}
	for _, t := range conv {
		var d time.Duration
		for _, r := range reqs[:len(t.Replies)] {
			d += r.ModelTime()
		}
		into[[2]int{t.Conv, t.Index}], reqs = d, reqs[len(t.Replies):]
	}
}
