package app

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
)

// KeyURLTTL is the life of a signed GET for a key; a URL is reused until
// 80% of it has passed.
const KeyURLTTL = 5 * time.Minute

// maxCachedURLs bounds the signed URL cache.
const maxCachedURLs = 10000

// KeyURL signs a GET for an attachment key, named after its upload name.
// The cache is keyed by owner and key, and committed attachments never
// change, so a hit is a key that passed KeyAccess for this owner.
type KeyURL struct {
	access *KeyAccess
	blobs  Blobs
	clock  Clock
	cache  *urlCache
}

func NewKeyURL(t store.Transactor, bind Binder, b Blobs, c Clock) *KeyURL {
	return &KeyURL{access: NewKeyAccess(t, bind), blobs: b, clock: c, cache: newURLCache(KeyURLTTL, maxCachedURLs)}
}

func signOptsForMeta(m ObjectMeta) blob.SignOpts {
	opts := blob.SignOpts{Method: http.MethodGet, TTL: KeyURLTTL, Filename: m.Name}
	if m.ID != "" {
		opts.ContentType = m.MediaType
	}
	return opts
}

func (u *KeyURL) Do(ctx context.Context, owner kernel.OwnerID, key string) (Signed, error) {
	now := u.clock.Now()
	ck := string(owner) + "\x00" + key
	if s, ok := u.cache.get(ck, now); ok {
		return s, nil
	}
	m, err := u.access.Do(ctx, owner, key)
	if err != nil {
		return Signed{}, err
	}
	s, err := u.blobs.SignedURL(ctx, key, signOptsForMeta(m))
	if err != nil {
		return Signed{}, err
	}
	u.cache.put(ck, s, now)
	return s, nil
}

// DoBatch signs a batch of owner attachment keys: cache hits return directly,
// all cache misses resolve in one KeyAccess.DoBatch DB snapshot, and each
// authorized key is signed in memory and stored in the URL cache.
func (u *KeyURL) DoBatch(ctx context.Context, owner kernel.OwnerID, keys []string) (map[string]Signed, map[string]error) {
	out := make(map[string]Signed, len(keys))
	errs := make(map[string]error)
	if len(keys) == 0 {
		return out, errs
	}
	now := u.clock.Now()
	seen := make(map[string]struct{}, len(keys))
	misses := make([]string, 0, len(keys))
	for _, key := range keys {
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		ck := string(owner) + "\x00" + key
		if s, ok := u.cache.get(ck, now); ok {
			out[key] = s
			continue
		}
		misses = append(misses, key)
	}
	if len(misses) == 0 {
		return out, errs
	}
	metas, aerrs := u.access.DoBatch(ctx, owner, misses)
	for key, err := range aerrs {
		errs[key] = err
	}
	for _, key := range misses {
		if _, failed := errs[key]; failed {
			continue
		}
		m, ok := metas[key]
		if !ok {
			continue
		}
		s, err := u.blobs.SignedURL(ctx, key, signOptsForMeta(m))
		if err != nil {
			errs[key] = err
			continue
		}
		u.cache.put(string(owner)+"\x00"+key, s, now)
		out[key] = s
	}
	return out, errs
}

// urlCache keeps signed URLs until 80% of their effective lifetime (bounded
// by both the requested TTL and the actual credential-capped ExpiresAt) has
// passed. Over its bound it drops the stale entries, then the oldest down to
// 80% of it.
type urlCache struct {
	mu      sync.Mutex
	fresh   time.Duration
	max     int
	entries map[string]cachedURL
}

type cachedURL struct {
	signed  Signed
	at      time.Time
	staleAt time.Time
}

func newURLCache(ttl time.Duration, max int) *urlCache {
	return &urlCache{fresh: ttl * 4 / 5, max: max, entries: map[string]cachedURL{}}
}

func (c *urlCache) stale(e cachedURL, now time.Time) bool {
	return now.After(e.staleAt)
}

func (c *urlCache) get(k string, now time.Time) (Signed, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[k]
	if !ok || c.stale(e, now) {
		return Signed{}, false
	}
	return e.signed, true
}

func (c *urlCache) put(k string, s Signed, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	fresh := c.fresh
	if !s.ExpiresAt.IsZero() {
		rem := s.ExpiresAt.Sub(now)
		if rem <= 0 {
			delete(c.entries, k)
			return
		}
		if rem*4/5 < fresh {
			fresh = rem * 4 / 5
		}
	}
	c.entries[k] = cachedURL{signed: s, at: now, staleAt: now.Add(fresh)}
	if len(c.entries) <= c.max {
		return
	}
	for key, e := range c.entries {
		if c.stale(e, now) {
			delete(c.entries, key)
		}
	}
	for len(c.entries) > c.max*4/5 {
		var oldest string
		for key, e := range c.entries {
			if key != k && (oldest == "" || e.at.Before(c.entries[oldest].at)) {
				oldest = key
			}
		}
		delete(c.entries, oldest)
	}
}

func (c *urlCache) invalidateKey(owner kernel.OwnerID, key string) {
	if c == nil || key == "" {
		return
	}
	ck := string(owner) + "\x00" + key
	c.mu.Lock()
	delete(c.entries, ck)
	c.mu.Unlock()
}

func (c *urlCache) invalidateOwner(owner kernel.OwnerID) {
	if c == nil || owner == "" {
		return
	}
	prefix := string(owner) + "\x00"
	c.mu.Lock()
	for k := range c.entries {
		if strings.HasPrefix(k, prefix) {
			delete(c.entries, k)
		}
	}
	c.mu.Unlock()
}

func (c *urlCache) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.entries)
}
