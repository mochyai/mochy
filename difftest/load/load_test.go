package load

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/difftest/newsys"
)

var (
	loadFlag   = flag.Bool("load", false, "run the load benchmark against the server")
	budgetFlag = flag.Bool("budget", false, "check the server's statements, transactions and round trips per turn against load/budget.json")
	levels     = flag.String("levels", "1,8,32,64", "concurrent conversations per level")
	runs       = flag.Int("runs", 3, "runs per level")
	chunks     = flag.Int("chunks", 4, "text chunks per answer")
	interval   = flag.Duration("interval", 40*time.Millisecond, "wait before each further chunk")
)

func workload(c int) Workload {
	return Workload{Conversations: c, Turns: 5, ToolEvery: 4,
		Pacing: Pacing{TTFT: 150 * time.Millisecond, Interval: *interval, Chunks: *chunks}}
}

func TestLoad(t *testing.T) {
	if !*loadFlag {
		t.Skip("load benchmark: run with -load (make load)")
	}
	admin := os.Getenv("DIFFTEST_PG_ADMIN_DSN")
	if admin == "" {
		admin = newsys.DefaultAdminDSN
	}
	if err := newsys.CheckAdminDSN(admin); err != nil {
		t.Fatal(err)
	}
	cache, _ := filepath.Abs(filepath.Join("..", ".cache"))
	newBin, newTree := newServer(t, cache)
	systems := []System{{Name: "new", Bin: newBin, Start: startNew}}
	out, stamp, cfg := setup(t, cache, admin)
	w := workload(0)
	rep := Report{Started: time.Now().Format(time.RFC3339), NewTree: newTree,
		Workload: map[string]any{"turns": w.Turns, "tool_every": w.ToolEvery, "ttft_ms": ms(w.Pacing.TTFT),
			"interval_ms": ms(w.Pacing.Interval), "chunks": w.Pacing.Chunks, "runs": *runs, "levels": *levels}}
	for _, c := range parseLevels(t, *levels) {
		byName := map[string]*Level{}
		for _, s := range systems {
			byName[s.Name] = &Level{System: s.Name, Conversations: c}
		}
		for i := range *runs {
			for j := range systems {
				s := systems[(i+j)%len(systems)] // alternate who goes first
				tag := fmt.Sprintf("%s_c%d_r%d", s.Name, c, i)
				begin := time.Now()
				raw, err := Run(context.Background(), cfg, s, workload(c), tag)
				if err != nil {
					rep.Failures = append(rep.Failures, tag+": "+err.Error())
					t.Errorf("%s: %v", tag, err)
					continue
				}
				m := MetricsOf(raw)
				byName[s.Name].Runs = append(byName[s.Name].Runs, m)
				t.Logf("%s: %d ok, errors %v, lat p50 %.0f ms, list p95 %.0f ms, missed %d, model calls %d/%d (%.0fs, log %s)",
					tag, m.OK, m.Errors, m.LatencyP50, m.ListP95, m.ListMissed, m.Called, m.Expected, time.Since(begin).Seconds(), raw.LogPath)
				t.Logf("%s: tool result %.160q", tag, m.ToolResult)
				saveWire(t, cfg, tag, raw)
				for _, r := range raw.Results {
					if r.Err != "" && r.Err != "skipped" {
						t.Logf("%s: conv %d turn %d tool %v session %s: %s", tag, r.Conv, r.Index, r.Tool, r.Session, r.Err)
					}
				}
				for _, p := range m.Problems() {
					rep.Failures = append(rep.Failures, tag+": "+p)
					t.Errorf("%s: %s", tag, p)
				}
			}
		}
		for _, s := range systems {
			lvl := byName[s.Name]
			lvl.Summarise()
			rep.Levels = append(rep.Levels, *lvl)
			for _, p := range ListSettleProblems([]Level{*lvl}) {
				rep.Failures = append(rep.Failures, p)
				t.Errorf("%s", p)
			}
		}
		write(t, out, stamp, rep) // after every level, so a cut run leaves what it got
	}
	fmt.Println(rep.Markdown())
	t.Logf("results: %s", filepath.Join(out, stamp+".{json,md}"))
}

// TestBudget runs the new server at HEAD and the budget's reference tree side by side the
// budget's Runs times under its workload, each on a fresh database counted
// on the wire (make budget), and fails on any run Problem or a reading
// over budget: the recorded numbers plus the median paired difference.
func TestBudget(t *testing.T) {
	if !*budgetFlag {
		t.Skip("budget check: run with -budget (make budget)")
	}
	b, err := ReadBudget("budget.json")
	if err != nil {
		t.Fatal(err)
	}
	admin := os.Getenv("DIFFTEST_PG_ADMIN_DSN")
	if admin == "" {
		admin = newsys.DefaultAdminDSN
	}
	if err := newsys.CheckAdminDSN(admin); err != nil {
		t.Fatal(err)
	}
	cache, _ := filepath.Abs(filepath.Join("..", ".cache"))
	bin, tree := newServer(t, cache)
	refBin, refTree, err := buildNew(mochyDir(), cache, b.Reference)
	if err != nil {
		t.Fatal(err)
	}
	_, stamp, cfg := setup(t, cache, admin)
	cfg.Count = true
	arms := []struct {
		name, bin, tree string
	}{{"head", bin, tree}, {"ref", refBin, refTree}}
	var head, ref []Metrics
	for i := range b.Runs {
		var got [2]Metrics
		var wg sync.WaitGroup
		for j, arm := range arms {
			wg.Go(func() {
				sys := System{Name: "new", Bin: arm.bin, Start: startNew}
				got[j] = budgetRun(t, cfg, sys, short(arm.tree), fmt.Sprintf("budget_%s_r%d_%s", stamp, i, arm.name), b.Load())
			})
		}
		wg.Wait()
		if t.Failed() {
			t.FailNow()
		}
		head, ref = append(head, got[0]), append(ref, got[1])
		t.Logf("run %d: head - ref per turn %+.1f statements, %+.1f transactions, %+.1f round trips", i,
			got[0].Statements-got[1].Statements, got[0].Transactions-got[1].Transactions, got[0].RoundTrips-got[1].RoundTrips)
	}
	d := Paired(head, ref)
	m := b.Reading(d)
	t.Logf("the new server %s against reference %s (%s): median difference per turn %+.1f statements, %+.1f transactions, %+.1f round trips; reading %.1f / %.1f / %.1f",
		short(tree), short(b.Reference), short(refTree), d.Statements, d.Transactions, d.RoundTrips, m.Statements, m.Transactions, m.RoundTrips)
	over, under := b.Check(m)
	for _, o := range over {
		t.Errorf("over budget: %s", o)
	}
	for _, u := range under {
		t.Logf("under budget: %s", u)
	}
}

// budgetRun is one counted run of sys; a run error or Problem fails t.
func budgetRun(t *testing.T, cfg Config, sys System, tree, tag string, w Workload) Metrics {
	raw, err := Run(context.Background(), cfg, sys, w, tag)
	if err != nil {
		t.Errorf("the new server %s %s: %v", tree, tag, err)
		return Metrics{}
	}
	saveWire(t, cfg, tag, raw)
	m := MetricsOf(raw)
	t.Logf("the new server %s %s: %d of %d turns; per turn %.1f statements, %.1f transactions, %.1f round trips (log %s)",
		tree, tag, m.OK, m.Turns, m.Statements, m.Transactions, m.RoundTrips, raw.LogPath)
	for _, p := range m.Problems() {
		t.Errorf("%s: %s", tag, p)
	}
	return m
}

// newServer is the new server built from HEAD, or DIFFTEST_NEW_BIN (a prebuilt new server, e.g.
// from a working tree under measurement), and what it was built from.
func newServer(t *testing.T, cache string) (string, string) {
	if bin := os.Getenv("DIFFTEST_NEW_BIN"); bin != "" {
		return bin, "bin:" + bin
	}
	bin, tree, err := buildNew(mochyDir(), cache, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	return bin, tree
}

// mochyDir is the mochy module, the repository root.
func mochyDir() string {
	dir, _ := filepath.Abs(filepath.Join("..", ".."))
	return dir
}

// setup makes .cache/load and the run config of this test. DIFFTEST_STMTS=1
// counts the database on the wire.
func setup(t *testing.T, cache, admin string) (string, string, Config) {
	out := filepath.Join(cache, "load")
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	stamp := time.Now().Format("20060102-150405")
	return out, stamp, Config{AdminDSN: admin, WorkDir: filepath.Join(out, "runs", stamp),
		ActivityWindow: 15 * time.Second, Keep: os.Getenv("DIFFTEST_KEEP") == "1",
		Count: os.Getenv("DIFFTEST_STMTS") == "1", Log: t.Logf}
}

// saveWire writes a counted run's statements by query text to stmts.json
// in its run directory.
func saveWire(t *testing.T, cfg Config, tag string, raw Raw) {
	if raw.Wire == nil {
		return
	}
	body, err := json.MarshalIndent(raw.Wire, "", "  ")
	if err == nil {
		err = os.WriteFile(filepath.Join(cfg.WorkDir, tag, "stmts.json"), body, 0o644)
	}
	if err != nil {
		t.Errorf("%s: stmts.json: %v", tag, err)
	}
}

func parseLevels(t *testing.T, s string) []int {
	var out []int
	for _, f := range strings.Split(s, ",") {
		n, err := strconv.Atoi(strings.TrimSpace(f))
		if err != nil || n < 1 {
			t.Fatalf("bad -levels %q", s)
		}
		out = append(out, n)
	}
	return out
}

// write puts the result in <stamp>.json and <stamp>.md, so a smaller
// later run never replaces a full one.
func write(t *testing.T, dir, stamp string, rep Report) {
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string][]byte{stamp + ".json": raw, stamp + ".md": []byte(rep.Markdown())} {
		if err := os.WriteFile(filepath.Join(dir, name), body, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
