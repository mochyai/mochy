package sqlite

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/obs"
	"github.com/mochyai/mochy/internal/store"
)

func TestPoolStatsOfAndAttachMetrics(t *testing.T) {
	t.Parallel()
	if got := store.PoolStatsOf(nil); got != nil {
		t.Fatalf("PoolStatsOf(nil) = %v, want nil", got)
	}
	store.AttachMetrics(nil, obs.NewMetrics(obs.Config{}))

	db := openT(t, testDSN(t.TempDir()))
	m := obs.NewMetrics(obs.Config{
		Pools: func() []obs.PoolStat { return store.PoolStatsOf(db) },
	})
	store.AttachMetrics(db, m)

	if err := db.InTx(t.Context(), func(context.Context, store.Tx) error { return nil }); err != nil {
		t.Fatalf("InTx: %v", err)
	}
	if err := db.Read(t.Context(), func(context.Context, store.Snapshot) error { return nil }); err != nil {
		t.Fatalf("Read: %v", err)
	}

	stats := store.PoolStatsOf(db)
	if len(stats) != 2 {
		t.Fatalf("len(PoolStatsOf) = %d, want 2 (%+v)", len(stats), stats)
	}
	names := map[string]bool{}
	for _, st := range stats {
		names[st.Name] = true
	}
	if !names["sqlite_write"] || !names["sqlite_read"] {
		t.Fatalf("pool names = %v, want sqlite_write and sqlite_read", names)
	}

	var buf bytes.Buffer
	m.WritePrometheus(&buf)
	out := buf.String()
	for _, want := range []string{
		`mochy_store_pool_connections{pool="sqlite_read",state="idle"}`,
		`mochy_store_pool_connections{pool="sqlite_write",state="idle"}`,
		`mochy_store_ops_total{op="tx",outcome="ok"} 1`,
		`mochy_store_ops_total{op="read",outcome="ok"} 1`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("metrics missing %q\ngot:\n%s", want, out)
		}
	}
}
