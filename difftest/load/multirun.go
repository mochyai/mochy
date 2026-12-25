package load

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/mochyai/difftest/fakeup"
	"github.com/mochyai/difftest/newsys"
)

// node is one new-server instance of a multi-instance run and the activity list it
// shows.
type node struct {
	p   *proc
	act *activity
}

// MultiRaw is what one multi-instance run measured. Raw holds the turns
// as one server's run does, with each turn's list delay taken on the
// instance that served it; Peer is the same delay on the other instance,
// which learns of the run only through the database and its hints.
type MultiRaw struct {
	Raw
	Peer        []time.Duration
	PeerMissing int
	Branches    map[int]string // the session each conversation opened
	Served      [Instances]int // turns each instance served
	Procs       [Instances]Usage
	Ledger      Ledger
}

// startNodes starts n instances on dsn one after another, so the first
// migrates before the second looks. They share one launch token, so a
// request is accepted by either, and the root key every server here shares.
// withActivity follows each instance's activity feed; a run that does not
// read the list leaves it off.
func startNodes(bin, dir, dsn, upstream string, n int, withActivity bool) ([]*node, error) {
	token := rand.Text()
	var nodes []*node
	for i := range n {
		p, err := startNewEnv(bin, filepath.Join(dir, fmt.Sprintf("n%d", i)), dsn, upstream, "MOCHY_LAUNCH_TOKEN="+token)
		if err != nil {
			stopNodes(nodes)
			return nil, err
		}
		nd := &node{p: p}
		nodes = append(nodes, nd)
		if !withActivity {
			continue
		}
		if nd.act, err = watchActivity(p); err != nil {
			stopNodes(nodes)
			return nil, err
		}
	}
	return nodes, nil
}

// stopNodes closes the lists and stops the servers, which drain; it
// returns the whole-life usage of each.
func stopNodes(nodes []*node) []Usage {
	var out []Usage
	for _, n := range nodes {
		if n.act != nil {
			n.act.close()
		}
		u, _ := n.p.stop(30 * time.Second)
		out = append(out, u)
	}
	return out
}

// session is what one conversation measured.
type session struct {
	results []Result
	delays  []time.Duration // on the instance that served the turn
	peer    []time.Duration // on the other one
	missing int
	peerMis int
	served  [Instances]int
	id      string
}

// converse sends the turns of one conversation, each to the next instance
// in turn, so every follow-up reaches a server that did not serve the turn
// before it. A turn is done once the list of the instance that served it
// and that of every other show its session settled.
func converse(ctx context.Context, nodes []*node, turns []Turn, offset int, window time.Duration) session {
	var s session
	for i, t := range turns {
		at := (offset + i) % len(nodes)
		r := sendTurn(ctx, nodes[at].p, runID(), s.id, t)
		s.results = append(s.results, r)
		s.served[at]++
		if s.id == "" {
			s.id = r.Session
		}
		if r.Err != "" && s.id == "" {
			s.results = append(s.results, unsent(turns[i+1:])...)
			return s
		}
		if r.Err != "" {
			continue
		}
		for j, n := range nodes {
			when, ok := n.act.settled(r.Session, t.Token, window)
			switch {
			case !ok && j == at:
				s.missing++
			case !ok:
				s.peerMis++
			case j == at:
				s.delays = append(s.delays, max(when.Sub(r.Finished), 0))
			default:
				s.peer = append(s.peer, max(when.Sub(r.Finished), 0))
			}
		}
	}
	return s
}

// watchLeases reads every lease key's generation every 50 ms until stop
// is called; stop returns the falls it saw. A read that fails is not a
// fall; the final read of the ledger is what the run answers for.
func watchLeases(ctx context.Context, dsn string) (stop func() []string) {
	ctx, cancel := context.WithCancel(ctx)
	var g Gens
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := pgx.Connect(ctx, dsn)
		if err != nil {
			return
		}
		defer conn.Close(context.Background())
		for tick := time.NewTicker(50 * time.Millisecond); ; {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
			}
			if read, err := readLeases(ctx, conn); err == nil {
				g.Observe(read)
			}
		}
	}()
	return func() []string { cancel(); <-done; return g.Falls }
}

// RunMulti measures Instances copies of the new server in bin on one fresh
// database and one fake upstream, w's sessions at once. There is no
// warm-up turn: every request the upstream sees is a planned one.
func RunMulti(ctx context.Context, cfg Config, bin string, w Workload, tag string) (MultiRaw, error) {
	up, err := fakeup.Start(model)
	if err != nil {
		return MultiRaw{}, err
	}
	defer up.Close()
	sched := w.Schedule("")
	raw := MultiRaw{Raw: Raw{Model: map[[2]int]time.Duration{}, Actual: map[[2]int]time.Duration{}}, Branches: map[int]string{}}
	for _, conv := range sched {
		for _, t := range conv {
			up.Push(t.Lane, t.Replies...)
			raw.Model[[2]int{t.Conv, t.Index}] = t.ModelTime()
		}
	}
	dsn, drop, err := newsys.CreateDB(ctx, cfg.AdminDSN, "multi_"+tag)
	if err != nil {
		return raw, err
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
	nodes, err := startNodes(bin, dir, dsn, up.URL(), Instances, true)
	if err != nil {
		return raw, err
	}
	raw.LogPath = filepath.Join(dir, "n0", "server.log")
	stopLeases := watchLeases(ctx, dsn)
	drive(ctx, cfg, nodes, sched, &raw)
	upstreamCheck(up, sched, &raw.Raw)
	for _, n := range nodes {
		f, r := n.act.counts()
		raw.Frames, raw.Reconnects = raw.Frames+f, raw.Reconnects+r
	}
	return raw, finish(ctx, nodes, stopLeases, dsn, &raw)
}

// drive sends every conversation at once and waits for all of them.
func drive(ctx context.Context, cfg Config, nodes []*node, sched [][]Turn, raw *MultiRaw) {
	var mu sync.Mutex
	var wg sync.WaitGroup
	start := time.Now()
	for c, conv := range sched {
		wg.Go(func() {
			s := converse(ctx, nodes, conv, c, cfg.ActivityWindow)
			mu.Lock()
			defer mu.Unlock()
			raw.add(c, s)
		})
	}
	wg.Wait()
	raw.Wall = time.Since(start)
}

func (m *MultiRaw) add(conv int, s session) {
	m.Results = append(m.Results, s.results...)
	m.Delays = append(m.Delays, s.delays...)
	m.Peer = append(m.Peer, s.peer...)
	m.Missing += s.missing
	m.PeerMissing += s.peerMis
	for i, n := range s.served {
		m.Served[i] += n
	}
	if s.id != "" {
		m.Branches[conv] = s.id
	}
}

// finish stops the servers, which drain, then the lease reads, and takes the
// ledger once nothing writes any more.
func finish(ctx context.Context, nodes []*node, stopLeases func() []string, dsn string, raw *MultiRaw) error {
	for i, u := range stopNodes(nodes) {
		raw.Procs[i] = u
		raw.Life.CPU, raw.Life.PeakRSS = raw.Life.CPU+u.CPU, raw.Life.PeakRSS+u.PeakRSS
	}
	falls := stopLeases()
	led, err := ReadLedger(ctx, dsn)
	led.GenFalls = falls
	raw.Ledger = led
	return err
}
