package app

import (
	"testing"
	"time"
)

func TestKeyURLCacheBounded(t *testing.T) {
	t.Parallel()
	c := newURLCache(KeyURLTTL, 4)
	for i, k := range []string{"a", "b", "c", "d", "e"} {
		c.put(k, Signed{URL: k}, t0.Add(time.Duration(i)*time.Second))
	}
	if n := c.len(); n > 4 {
		t.Fatalf("cache holds %d, want at most 4", n)
	}
	if _, ok := c.get("e", t0.Add(5*time.Second)); !ok {
		t.Fatal("newest entry dropped")
	}
}

func TestKeyURLCacheShorterCredentialExpiry(t *testing.T) {
	t.Parallel()
	c := newURLCache(KeyURLTTL, 4)
	c.put("k", Signed{URL: "signed", ExpiresAt: t0.Add(time.Minute)}, t0)
	if _, ok := c.get("k", t0.Add(48*time.Second)); !ok {
		t.Fatal("cache hit within 80% of credential expiry")
	}
	if s, ok := c.get("k", t0.Add(49*time.Second)); ok {
		t.Fatalf("cache hit past 80%% of credential expiry: %+v", s)
	}
	if s, ok := c.get("k", t0.Add(2*time.Minute)); ok {
		t.Fatalf("cache returned expired URL: expires %s, now %s", s.ExpiresAt, t0.Add(2*time.Minute))
	}
	c.put("dead", Signed{URL: "dead", ExpiresAt: t0}, t0)
	if _, ok := c.get("dead", t0); ok {
		t.Fatal("already-expired URL was cached")
	}
}
