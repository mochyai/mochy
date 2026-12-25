package load

import (
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mochyai/difftest/newsys"
)

var multiFlag = flag.Bool("multi", false, "run the multi-instance load test (TestLoadMulti)")

// TestLoadMulti puts two new-server instances on one PostgreSQL under the plan's
// 64 sessions of 10 rounds (DIFFTEST_MULTI_SESSIONS and DIFFTEST_MULTI_ROUNDS
// change the scale). Every turn goes to the other instance than the one
// before it. It fails on any turn in error, unsent or never settled on
// either instance's list, a model call off the plan, a charge that is
// missing, doubled or another reply's, and a lease generation that went
// back. Latencies are reported, never asserted.
func TestLoadMulti(t *testing.T) {
	if !*multiFlag {
		t.Skip("multi-instance load: run with -multi (make load)")
	}
	scale, err := ScaleFromEnv(os.Getenv)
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
	out, stamp, cfg := setup(t, cache, admin)
	w := scale.Workload()
	begin := time.Now()
	raw, err := RunMulti(context.Background(), cfg, bin, w, "multi_"+stamp)
	if err != nil {
		t.Errorf("run: %v (log %s)", err, raw.LogPath)
	}
	for _, p := range MultiProblems(w, raw) {
		t.Error(p)
	}
	rep := reportOf(scale, tree, raw)
	t.Logf("%d sessions x %d rounds on %d instances, %d turns, served %v, wall %.0fs (total %.0fs, log %s)",
		scale.Sessions, scale.Rounds, Instances, len(raw.Results), raw.Served, raw.Wall.Seconds(), time.Since(begin).Seconds(), raw.LogPath)
	t.Logf("latency net of model time p50 %.0f ms p95 %.0f ms; settled on the serving list p95 %.0f ms, on its peer p95 %.0f ms",
		rep.LatencyP50, rep.LatencyP95, rep.ServedP95, rep.PeerP95)
	body, _ := json.MarshalIndent(rep, "", "  ")
	if err := os.WriteFile(filepath.Join(out, "multi-"+stamp+".json"), body, 0o644); err != nil {
		t.Error(err)
	}
}
