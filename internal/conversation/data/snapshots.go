package data

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store/query"
)

const (
	defaultSnapshotCacheSize = 1024
	snapshotQueryChunk       = 500
	// snapshotPutCacheTTL bounds how long Put skips INSERT ... ON CONFLICT DO
	// NOTHING for a cached hash. Strictly shorter than conversation's 30-day
	// purge retention so a long-lived peer process can never skip re-inserting
	// a snapshot deleted by another process after retention expired.
	snapshotPutCacheTTL = 24 * time.Hour
)

type snapshotCacheEntry struct {
	snap  wire.ToolSnapshot
	putAt time.Time
}

// snapshotCache is a bounded, thread-safe, per-Store cache of immutable
// content-addressed ToolSnapshots. Read entries stay valid while referenced;
// Put skip entries expire within snapshotPutCacheTTL and purged hashes are
// evicted on commit.
type snapshotCache struct {
	mu    sync.RWMutex
	cap   int
	items map[string]snapshotCacheEntry
	order []string
}

func newSnapshotCache(capacity int) *snapshotCache {
	if capacity <= 0 {
		capacity = defaultSnapshotCacheSize
	}
	return &snapshotCache{
		cap:   capacity,
		items: make(map[string]snapshotCacheEntry, min(capacity, 64)),
	}
}

func (c *snapshotCache) hasPut(hash string, now time.Time) bool {
	if c == nil || hash == "" {
		return false
	}
	c.mu.RLock()
	e, ok := c.items[hash]
	c.mu.RUnlock()
	if !ok || e.putAt.IsZero() {
		return false
	}
	return !now.Before(e.putAt) && now.Sub(e.putAt) < snapshotPutCacheTTL
}

func (c *snapshotCache) get(hashes []string) (found map[string]wire.ToolSnapshot, missing []string) {
	seen := make(map[string]struct{}, len(hashes))
	if c != nil {
		c.mu.RLock()
		defer c.mu.RUnlock()
	}
	for _, h := range hashes {
		if h == "" {
			continue
		}
		if _, dup := seen[h]; dup {
			continue
		}
		seen[h] = struct{}{}
		if c != nil {
			if e, ok := c.items[h]; ok {
				if found == nil {
					found = make(map[string]wire.ToolSnapshot, len(hashes))
				}
				found[h] = cloneSnapshot(e.snap)
				continue
			}
		}
		missing = append(missing, h)
	}
	slices.Sort(missing)
	return found, missing
}

func (c *snapshotCache) put(snaps []wire.ToolSnapshot, putAt time.Time) {
	if c == nil || len(snaps) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, s := range snaps {
		if s.Hash == "" {
			continue
		}
		if e, exists := c.items[s.Hash]; exists {
			if !putAt.IsZero() {
				e.putAt = putAt
				c.items[s.Hash] = e
			}
			continue
		}
		if len(c.items) >= c.cap && len(c.order) > 0 {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.items, evict)
		}
		c.items[s.Hash] = snapshotCacheEntry{snap: cloneSnapshot(s), putAt: putAt}
		c.order = append(c.order, s.Hash)
	}
}

func (c *snapshotCache) evict(hashes []string) {
	if c == nil || len(hashes) == 0 {
		return
	}
	drop := make(map[string]struct{}, len(hashes))
	for _, h := range hashes {
		if h != "" {
			drop[h] = struct{}{}
		}
	}
	if len(drop) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for h := range drop {
		delete(c.items, h)
	}
	c.order = slices.DeleteFunc(c.order, func(h string) bool {
		_, ok := drop[h]
		return ok
	})
}

func cloneSnapshot(s wire.ToolSnapshot) wire.ToolSnapshot {
	if s.ParamsJSON != nil {
		s.ParamsJSON = json.RawMessage(bytes.Clone(s.ParamsJSON))
	}
	return s
}

// snapshots implements app.SnapshotRepo over conv_tool_snapshots with the
// Store's bounded immutable cache.
type snapshots struct{ *repos }

// Put writes every snapshot not already confirmed in this Store's cache using
// INSERT ... ON CONFLICT (hash) DO UPDATE (refreshing created_at and taking the
// row lock on PostgreSQL so concurrent PurgeUnusedSnapshots serializes behind
// uncommitted Put transactions), sorted by hash for deadlock-free PG
// concurrency, and populates the cache with the authoritative DB row strictly
// via tx.OnCommit so rolled-back transactions never pollute it.
func (r snapshots) Put(_ context.Context, snaps []wire.ToolSnapshot, now time.Time) error {
	tx, err := r.writeTx()
	if err != nil {
		return err
	}
	if len(snaps) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(snaps))
	pending := make([]wire.ToolSnapshot, 0, len(snaps))
	for i, s := range snaps {
		if s.Hash == "" || s.Name == "" {
			return fmt.Errorf("conversation/sqlstore: tool snapshot %d missing hash or name", i)
		}
		if _, dup := seen[s.Hash]; dup {
			continue
		}
		seen[s.Hash] = struct{}{}
		if r.snaps.hasPut(s.Hash, now) {
			continue
		}
		pending = append(pending, cloneSnapshot(s))
	}
	if len(pending) == 0 {
		return nil
	}
	slices.SortFunc(pending, func(a, b wire.ToolSnapshot) int {
		return cmp.Compare(a.Hash, b.Hash)
	})
	q := query.Of(tx)
	confirmed := make([]wire.ToolSnapshot, 0, len(pending))
	for _, s := range pending {
		var (
			stored wire.ToolSnapshot
			params string
		)
		stored.Hash = s.Hash
		err := q.QueryRow(
			`INSERT INTO conv_tool_snapshots (hash, name, description, params_json, compat_version, created_at)
			 VALUES (?, ?, ?, ?, ?, ?)
			 ON CONFLICT (hash) DO UPDATE SET created_at = CASE
			   WHEN conv_tool_snapshots.created_at < excluded.created_at THEN excluded.created_at
			   ELSE conv_tool_snapshots.created_at
			 END
			 RETURNING name, description, params_json, compat_version`,
			s.Hash, s.Name, s.Desc, string(s.ParamsJSON), s.CompatVersion, now,
		).Scan(&stored.Name, &stored.Desc, &params, &stored.CompatVersion)
		if err != nil {
			return err
		}
		if params != "" {
			stored.ParamsJSON = json.RawMessage(params)
		}
		confirmed = append(confirmed, stored)
	}
	if len(confirmed) > 0 {
		cache := r.snaps
		tx.OnCommit(func() {
			cache.put(confirmed, now)
		})
	}
	return nil
}

// Get returns all requested snapshots present in the cache or DB. Hashes already
// cached incur zero SQL; misses are fetched in batched IN queries on the bound
// snapshot. Inside a write Tx, cache population is deferred to tx.OnCommit so an
// aborted Tx cannot cache uncommitted rows it wrote itself.
func (r snapshots) Get(_ context.Context, hashes []string) (map[string]wire.ToolSnapshot, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	found, missing := r.snaps.get(hashes)
	if len(missing) == 0 {
		return found, nil
	}
	var fetched []wire.ToolSnapshot
	for start := 0; start < len(missing); start += snapshotQueryChunk {
		end := min(start+snapshotQueryChunk, len(missing))
		rows, err := r.queryChunk(missing[start:end])
		if err != nil {
			return nil, err
		}
		for _, s := range rows {
			if found == nil {
				found = make(map[string]wire.ToolSnapshot, len(hashes))
			}
			found[s.Hash] = cloneSnapshot(s)
			fetched = append(fetched, s)
		}
	}
	if len(fetched) > 0 {
		cache := r.snaps
		if r.tx != nil {
			r.tx.OnCommit(func() {
				cache.put(fetched, time.Time{})
			})
		} else {
			cache.put(fetched, time.Time{})
		}
	}
	return found, nil
}

func (r snapshots) queryChunk(chunk []string) ([]wire.ToolSnapshot, error) {
	args := make([]any, len(chunk))
	for i, h := range chunk {
		args[i] = h
	}
	stmt := `SELECT hash, name, description, params_json, compat_version FROM conv_tool_snapshots WHERE hash IN (?` +
		strings.Repeat(", ?", len(chunk)-1) + `)`
	rows, err := r.q.Query(stmt, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []wire.ToolSnapshot
	for rows.Next() {
		var s wire.ToolSnapshot
		var params string
		if err := rows.Scan(&s.Hash, &s.Name, &s.Desc, &params, &s.CompatVersion); err != nil {
			return nil, err
		}
		if params != "" {
			s.ParamsJSON = json.RawMessage(params)
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
