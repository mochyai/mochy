package data

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/msg/wire"
)

func TestSnapshotCacheBoundedEvictionAndClone(t *testing.T) {
	t.Parallel()
	c := newSnapshotCache(2)
	s1 := wire.ToolSnapshot{Hash: "h1", Name: "T1", ParamsJSON: json.RawMessage(`{"a":1}`), CompatVersion: 1}
	s2 := wire.ToolSnapshot{Hash: "h2", Name: "T2", ParamsJSON: json.RawMessage(`{"b":2}`), CompatVersion: 1}
	s3 := wire.ToolSnapshot{Hash: "h3", Name: "T3", ParamsJSON: json.RawMessage(`{"c":3}`), CompatVersion: 1}

	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	c.put([]wire.ToolSnapshot{s1, s2}, t0)
	if !c.hasPut("h1", t0) || c.hasPut("h1", t0.Add(snapshotPutCacheTTL)) {
		t.Fatalf("hasPut TTL mismatch")
	}
	found, missing := c.get([]string{"h1", "h2", "h1"})
	if len(missing) != 0 || len(found) != 2 {
		t.Fatalf("get after put = (%d found, %v missing), want 2 found, 0 missing", len(found), missing)
	}

	// Mutating caller's returned ParamsJSON must not corrupt the cache.
	found["h1"].ParamsJSON[0] = 'X'
	again, _ := c.get([]string{"h1"})
	if !bytes.Equal(again["h1"].ParamsJSON, []byte(`{"a":1}`)) {
		t.Fatalf("cache entry mutated via returned slice: %s", again["h1"].ParamsJSON)
	}

	// Inserting a 3rd entry into capacity-2 cache evicts the oldest (h1).
	c.put([]wire.ToolSnapshot{s3}, time.Time{})
	if c.hasPut("h3", t0) {
		t.Fatal("read-populated cache entry must not suppress Put")
	}
	found, missing = c.get([]string{"h1", "h2", "h3"})
	if len(found) != 2 || len(missing) != 1 || missing[0] != "h1" {
		t.Fatalf("after eviction = (%v found, %v missing), want h2/h3 found and [h1] missing", found, missing)
	}
	c.evict([]string{"h2"})
	found, missing = c.get([]string{"h2", "h3"})
	if len(found) != 1 || len(missing) != 1 || missing[0] != "h2" {
		t.Fatalf("after explicit evict = (%v found, %v missing), want h3 found and [h2] missing", found, missing)
	}
}
