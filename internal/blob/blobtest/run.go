// Package blobtest is the contract suite every blob.Store provider must pass.
package blobtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"math/rand/v2"
	"net/http"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

// Subject is one fresh, empty provider instance under test.
type Subject struct {
	// Store is the provider.
	Store blob.Store
	// AckLost writes to the same objects as Store, but every Put whose write
	// commits returns a transport error anyway, as if the acknowledgement was
	// lost (s3: a proxy dropping the response; localfs: a failure injected
	// after link).
	AckLost blob.Store
	// Client fetches signed URLs; nil means http.DefaultClient.
	Client *http.Client
	// OwnHandler is set when the provider serves signed URLs itself (localfs):
	// non-inline downloads must then also carry nosniff and a CSP sandbox.
	// A provider that does not names OwnHandler in NotApplicable.
	OwnHandler bool
	// CreateOnly is set when the provider enforces atomic create-only on a
	// key even for distinct content (localfs, in-memory). Providers that omit
	// conditional write headers for broad S3 compatibility name CreateOnly in
	// NotApplicable; they still verify idempotent same-content retries.
	CreateOnly bool
	// NotApplicable says why the provider lacks optional capabilities.
	NotApplicable contract.NotApplicable
	// UnlistedUnderObject, when not empty, says why the backend cannot list
	// a key that continues another object's key past a "/" ("a/b" beside
	// "a"): MinIO keeps both objects but lists only the shorter. KeyRules
	// then checks such keys through Stat and Get only. S3 lists both.
	UnlistedUnderObject string
}

func (s Subject) client() *http.Client {
	if s.Client != nil {
		return s.Client
	}
	return http.DefaultClient
}

// LargeSize exceeds the 20MB multipart threshold of blob/s3.
const LargeSize = 21 << 20

// Run runs every contract case, each against a Subject from newSubject.
func Run(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Helper()
	runCases(t, newSubject, false)
}

// RunParallel runs every contract case concurrently via t.Parallel(). Callers
// whose newSubject (or parent test) uses t.Setenv must use Run instead.
func RunParallel(t *testing.T, newSubject func(t *testing.T) Subject) {
	t.Helper()
	runCases(t, newSubject, true)
}

func runCases(t *testing.T, newSubject func(t *testing.T) Subject, parallel bool) {
	t.Helper()
	for _, c := range cases() {
		t.Run(c.name, func(t *testing.T) {
			if parallel {
				t.Parallel()
			}
			s := newSubject(t)
			s.NotApplicable.Known(t, "OwnHandler", "CreateOnly")
			c.fn(t, s)
		})
	}
}

type testCase struct {
	name string
	fn   func(t *testing.T, s Subject)
}

func cases() []testCase {
	return []testCase{
		{"RoundTrip", testRoundTrip},
		{"Integrity", testIntegrity},
		{"NotFound", testNotFound},
		{"CreateOnly", testCreateOnly},
		{"AckLost", testAckLost},
		{"AtomicVisibility", testAtomicVisibility},
		{"DeleteWhileReading", testDeleteWhileReading},
		{"Range", testRange},
		{"KeyRules", testKeyRules},
		{"List", testList},
		{"SignedURLGet", testSignedGet},
		{"SignedURLPut", testSignedPut},
		{"UnmeasuredPut", testUnmeasuredPut},
		{"UnmeasuredPutEmptyType", testUnmeasuredPutEmptyType},
		{"Capabilities", testCapabilities},
	}
}

type payloadKey struct {
	n    int
	seed byte
}

type cachedPayload struct {
	data []byte
	sum  blob.SHA256
}

var payloadCache = struct {
	mu   sync.RWMutex
	byK  map[payloadKey]cachedPayload
	byPt map[*byte]cachedPayload
}{
	byK:  map[payloadKey]cachedPayload{},
	byPt: map[*byte]cachedPayload{},
}

// payload returns n deterministic pseudo-random read-only bytes derived from
// seed. Results and their SHA-256 digests are cached so repeated contract
// subtests avoid regenerating and re-hashing 21 MiB buffers.
func payload(n int, seed byte) []byte {
	k := payloadKey{n: n, seed: seed}
	payloadCache.mu.RLock()
	if c, ok := payloadCache.byK[k]; ok {
		payloadCache.mu.RUnlock()
		return c.data
	}
	payloadCache.mu.RUnlock()

	b := make([]byte, n)
	_, _ = rand.NewChaCha8([32]byte{seed}).Read(b)
	sum := sha256.Sum256(b)

	payloadCache.mu.Lock()
	if c, ok := payloadCache.byK[k]; ok {
		payloadCache.mu.Unlock()
		return c.data
	}
	entry := cachedPayload{data: b, sum: sum}
	payloadCache.byK[k] = entry
	if len(b) > 0 {
		payloadCache.byPt[&b[0]] = entry
	}
	payloadCache.mu.Unlock()
	return b
}

func digest(b []byte) blob.SHA256 {
	if len(b) > 0 {
		payloadCache.mu.RLock()
		c, ok := payloadCache.byPt[&b[0]]
		payloadCache.mu.RUnlock()
		if ok && len(c.data) == len(b) {
			return c.sum
		}
	}
	return sha256.Sum256(b)
}

func declare(b []byte, contentType string) blob.PutOpts {
	return blob.PutOpts{ContentType: contentType, Size: int64(len(b)), SHA256: digest(b)}
}

func mustPut(t *testing.T, st blob.Store, key string, b []byte, contentType string) blob.Info {
	t.Helper()
	info, err := st.Put(context.Background(), key, bytes.NewReader(b), declare(b, contentType))
	if err != nil {
		t.Fatalf("Put(%q): %v", key, err)
	}
	return info
}

func mustRead(t *testing.T, st blob.Store, key string, opts blob.GetOpts) ([]byte, blob.Info) {
	t.Helper()
	rc, info, err := st.Get(context.Background(), key, opts)
	if err != nil {
		t.Fatalf("Get(%q, %+v): %v", key, opts, err)
	}
	defer rc.Close()
	b, err := io.ReadAll(rc)
	if err != nil {
		t.Fatalf("read %q: %v", key, err)
	}
	return b, info
}

// wantContent checks that key holds exactly b with the given content type,
// through both Stat and Get.
func wantContent(t *testing.T, st blob.Store, key string, b []byte, contentType string) {
	t.Helper()
	want := blob.Info{Key: key, Size: int64(len(b)), ContentType: contentType, SHA256: digest(b)}
	info, err := st.Stat(context.Background(), key)
	if err != nil {
		t.Fatalf("Stat(%q): %v", key, err)
	}
	if info != want {
		t.Fatalf("Stat(%q) = %+v, want %+v", key, info, want)
	}
	got, ginfo := mustRead(t, st, key, blob.Whole)
	if ginfo != want {
		t.Fatalf("Get(%q) info = %+v, want %+v", key, ginfo, want)
	}
	if !bytes.Equal(got, b) {
		t.Fatalf("Get(%q) returned %d bytes differing from the %d written", key, len(got), len(b))
	}
}

// wantAbsent checks that key does not exist through Stat and Get.
func wantAbsent(t *testing.T, st blob.Store, key string) {
	t.Helper()
	if _, err := st.Stat(context.Background(), key); !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Stat(%q) = %v, want ErrNotFound", key, err)
	}
	rc, _, err := st.Get(context.Background(), key, blob.Whole)
	if err == nil {
		rc.Close()
	}
	if !errors.Is(err, blob.ErrNotFound) {
		t.Fatalf("Get(%q) = %v, want ErrNotFound", key, err)
	}
}

func wantErr(t *testing.T, what string, err, target error) {
	t.Helper()
	if !errors.Is(err, target) {
		t.Fatalf("%s = %v, want %v", what, err, target)
	}
}
