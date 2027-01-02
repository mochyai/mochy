// Package blob defines the object store seam: immutable objects whose bytes
// are verified against a declared size and SHA-256.
//
// Providers (blob/localfs, blob/s3) satisfy Store structurally and must pass
// the contract suite in blob/blobtest. The store has no fence and no part in
// store.Tx: write the object first, then commit a reference to it in a fenced
// transaction. Each key is minted by a single writer for one content digest
// and never reused, which makes a retried Put of the same bytes idempotent
// whether the provider returns nil or ErrExists.
package blob

import (
	"context"
	"errors"
	"io"
	"iter"
	"net/http"
	"time"
)

// Store is an object store. All methods are safe for concurrent use.
// Objects are immutable once written: there is no overwrite and no CAS.
type Store interface {
	// Put verifies Size and SHA256 while writing; on a mismatch it returns
	// ErrMismatch and the object is not created. Callers bind each key to a
	// single content digest before writing: repeating a Put for the same key
	// and bytes either succeeds or returns ErrExists with the content unchanged.
	// Providers with atomic create-only semantics (localfs) also return
	// ErrExists when a key already exists with other content. A nil error means
	// the object is durable and completely visible.
	//
	// Only four outcomes are definite: ErrExists, ErrMismatch, ErrInvalidKey,
	// and ctx cancelled before anything was sent. Every other error leaves the
	// outcome unknown: the key is either absent or holds this write.
	Put(ctx context.Context, key string, r io.Reader, opts PutOpts) (Info, error)

	// Get returns the whole object, or the span selected by opts (Length < 0
	// reads to the end). Info always describes the whole object. The caller
	// closes the reader. An out-of-bounds span returns ErrInvalidRange.
	Get(ctx context.Context, key string, opts GetOpts) (io.ReadCloser, Info, error)

	// Stat reads metadata only; SHA256 is the value verified at write time.
	// A missing key returns ErrNotFound.
	Stat(ctx context.Context, key string) (Info, error)

	// Delete is unconditional and idempotent: a missing key returns nil.
	// Re-creating the same key right after a delete is not guaranteed.
	Delete(ctx context.Context, key string) error

	// List walks the objects whose key starts with prefix, in no order.
	// It serves operations, never GC.
	List(ctx context.Context, prefix string) iter.Seq2[ListEntry, error]

	// SignedURL issues a URL limited in time and method. GET allows a TTL up
	// to MaxGetTTL. PUT allows a TTL up to MaxPutTTL and binds Size (at most
	// MaxPutSize), ContentType and SHA256. Unmeasured PUTs use a temporary
	// StagingKey and require validation before use.
	SignedURL(ctx context.Context, key string, opts SignOpts) (Signed, error)

	// Capabilities returns the capability bits fixed at construction; they
	// do not change for the life of the process.
	Capabilities() Caps
}

// SHA256 is the digest of an object's full content.
type SHA256 [32]byte

// PutOpts declares what a Put must write.
type PutOpts struct {
	ContentType string
	Size        int64
	SHA256      SHA256
}

// GetOpts selects Length bytes from Offset; Length < 0 reads to the end.
// The zero value selects zero bytes, so whole-object reads pass Whole.
type GetOpts struct{ Offset, Length int64 }

// Whole selects the entire object.
var Whole = GetOpts{Offset: 0, Length: -1}

// Info is an object's metadata.
type Info struct {
	Key         string
	Size        int64
	ContentType string
	SHA256      SHA256
}

// ListEntry is one object seen by List. S3 listings carry neither the content
// type nor the checksum, and List's uses need neither.
type ListEntry struct {
	Key  string
	Size int64
}

// SignOpts describes a signed URL. ContentType, Size and SHA256 bind a PUT;
// on a GET, ContentType optionally supplies the stored media type and Filename
// names the download.
type SignOpts struct {
	Method string // http.MethodGet or http.MethodPut
	TTL    time.Duration
	// ContentType binds the uploaded media type on a PUT. For a GET, when
	// non-empty it supplies the object's authoritative stored media type so
	// providers compute Download(opts.ContentType, opts.Filename, opts.Attachment)
	// directly without a storage Stat round-trip; when empty, providers read
	// stored metadata via Stat.
	ContentType string
	Size        int64
	SHA256      SHA256
	Filename    string
	// Attachment forces Content-Disposition: attachment on a GET even when the
	// object's Content-Type is InlineSafe, so cross-origin downloads never
	// navigate the browser tab inline.
	Attachment bool
	// Unmeasured permits a legacy PUT without a declared size or digest.
	// It is restricted to StagingKey. Whether a second PUT to the URL
	// replaces the temporary object or is refused is up to the provider, so
	// the caller freezes the bytes it measured with Put before use;
	// Info.SHA256 may be zero for the temporary object.
	Unmeasured bool
}

// Signed is a signed URL. ExpiresAt is the earlier of the requested TTL and
// the credential expiry. Headers must be sent by the client unchanged.
type Signed struct {
	URL       string
	Method    string
	Headers   http.Header
	ExpiresAt time.Time
}

// Caps are a provider's capability bits.
type Caps struct {
	// PublicURLReachable reports whether a third party on the public internet
	// (a model vendor) can fetch a signed GET URL. When false, images are
	// inlined into model requests.
	PublicURLReachable bool
	// PublicOrigin is the scheme://host[:port] origin of signed public URLs
	// when PublicURLReachable is true, or empty otherwise.
	PublicOrigin string
}

// Errors are matched with errors.Is. Any other error is a transport failure
// whose outcome is unknown.
var (
	ErrNotFound     = errors.New("blob: not found")
	ErrExists       = errors.New("blob: already exists")
	ErrMismatch     = errors.New("blob: content does not match declared size or sha256")
	ErrInvalidKey   = errors.New("blob: invalid key")
	ErrInvalidRange = errors.New("blob: invalid range")
)
