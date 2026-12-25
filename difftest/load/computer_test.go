package load

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/difftest/newsys"
)

var computerFlag = flag.Bool("budget-computer", false, "check the computer workload's per-turn database cost against load/budget.json (make budget-computer)")

// TestComputerBudget runs the new server at HEAD and the budget's computer reference side
// by side under a workload whose tool turns run exec_command on a paired
// computer, each on a fresh database counted on the wire, and fails on any
// run Problem or a reading over the row. DIFFTEST_RECORD=1 records the
// reference's absolute numbers without checking; DIFFTEST_BUDGET_RUNS
// shrinks a smoke run without changing the workload. The recorded row is
// per turn, and a run's tail (its list settle) is spread over the turns, so
// the conversation count cannot change without changing what is measured.
func TestComputerBudget(t *testing.T) {
	if !*computerFlag {
		t.Skip("computer budget: run with -budget-computer (make budget-computer)")
	}
	b, err := ReadComputerBudget("budget.json")
	if err != nil {
		t.Fatal(err)
	}
	runs := b.Runs
	if v := os.Getenv("DIFFTEST_BUDGET_RUNS"); v != "" {
		if runs, err = positive(v, "DIFFTEST_BUDGET_RUNS"); err != nil {
			t.Fatal(err)
		}
	}
	admin := adminForTest(t)
	cache, _ := filepath.Abs(filepath.Join("..", ".cache"))
	_, stamp, cfg := setup(t, cache, admin)
	cfg.Count = true

	refBin, refTree, err := buildNew(mochyDir(), cache, b.Reference)
	if err != nil {
		t.Fatal(err)
	}
	refClient, _, err := buildNewClient(mochyDir(), cache, b.Reference)
	if err != nil {
		t.Fatal(err)
	}
	refPair := &computerPairing{client: refClient}
	refSys := System{Name: "new", Bin: refBin, Start: startNewMachines, Pair: refPair.pair}
	workload := b.Load()

	if os.Getenv("DIFFTEST_RECORD") == "1" {
		var refs []Metrics
		for i := range runs {
			m := budgetRun(t, cfg, refSys, short(refTree), fmt.Sprintf("computer_ref_r%d_%s", i, stamp), workload)
			if err := refPair.ran(); err != nil {
				t.Fatal(err)
			}
			if t.Failed() {
				t.FailNow()
			}
			refs = append(refs, m)
		}
		med := Median(refs)
		t.Logf("record reference %s: statements %.1f, transactions %.1f, round trips %.1f", short(b.Reference),
			med.Statements, med.Transactions, med.RoundTrips)
		return
	}

	headBin, headTree := newServer(t, cache)
	headClient, _, err := buildNewClient(mochyDir(), cache, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	headPair := &computerPairing{client: headClient}
	arms := []struct {
		name string
		sys  System
		tree string
		pair *computerPairing
	}{
		{"head", System{Name: "new", Bin: headBin, Start: startNewMachines, Pair: headPair.pair}, headTree, headPair},
		{"ref", refSys, refTree, refPair},
	}
	var head, ref []Metrics
	for i := range runs {
		var got [2]Metrics
		var wg sync.WaitGroup
		for j, arm := range arms {
			wg.Go(func() {
				got[j] = budgetRun(t, cfg, arm.sys, short(arm.tree), fmt.Sprintf("computer_%s_r%d_%s", arm.name, i, stamp), workload)
				if err := arm.pair.ran(); err != nil {
					t.Error(err)
				}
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
		short(headTree), short(b.Reference), short(refTree), d.Statements, d.Transactions, d.RoundTrips, m.Statements, m.Transactions, m.RoundTrips)
	over, under := b.Check(m)
	for _, o := range over {
		t.Errorf("over budget: %s", o)
	}
	for _, u := range under {
		t.Logf("under budget: %s", u)
	}
}

// computerPairing is a System's Pair: it pairs a computer with p, waits
// until the server lists it online so the workload's mounting turn runs,
// and remembers the client's workdir for the marker check.
type computerPairing struct {
	client string
	work   string
}

func (c *computerPairing) pair(ctx context.Context, p *proc, dir string) (string, func(), error) {
	pc, err := newsys.PairComputer(ctx, p.api, p.token, c.client, filepath.Join(dir, "computer"))
	if err != nil {
		return "", nil, err
	}
	if err := waitOnline(ctx, p, pc.ID()); err != nil {
		pc.Stop()
		return "", nil, err
	}
	c.work = filepath.Join(dir, "computer", "work")
	return pc.ID(), pc.Stop, nil
}

// ran checks that exec_command wrote its marker in the computer's workdir:
// a turn that fell back to a sandbox would leave it elsewhere.
func (c *computerPairing) ran() error {
	if _, err := os.Stat(filepath.Join(c.work, execMarker)); err != nil {
		return fmt.Errorf("exec_command did not run on the paired computer: %w", err)
	}
	return nil
}

// waitOnline waits until GET /machines lists id as connected.
func waitOnline(ctx context.Context, p *proc, id string) error {
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, p.api+"/machines", nil)
		p.auth(req)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			var body struct {
				Machines []struct {
					ID     string `json:"id"`
					Online bool   `json:"online"`
				} `json:"machines"`
			}
			err = json.NewDecoder(resp.Body).Decode(&body)
			resp.Body.Close()
			if err == nil {
				for _, m := range body.Machines {
					if m.ID == id && m.Online {
						return nil
					}
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-p.done:
			return fmt.Errorf("load: server exited while pairing computer %s", id)
		case <-time.After(100 * time.Millisecond):
		}
	}
	return fmt.Errorf("load: computer %s never came online", id)
}

// positive reads a positive whole number from env, named name.
func positive(v, name string) (int, error) {
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 {
		return 0, fmt.Errorf("load: %s=%q: want a positive whole number", name, v)
	}
	return n, nil
}
