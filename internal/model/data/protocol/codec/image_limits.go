package codec

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/llm"

	"github.com/mochyai/mochy/internal/egress"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// MaxImageRequestBytes bounds the encoded request, including its references.
const MaxImageRequestBytes = 24 << 20

// MaxImageResponseBytes bounds a reply that may carry inline images
// (24 MiB), so an oversized base64 payload cannot amplify memory.
const MaxImageResponseBytes = 24 << 20

// MaxBatchImageBytes caps cumulative decoded image bytes across all items
// returned by a single pure-image or multimodal response (32 MiB).
const MaxBatchImageBytes = 32 << 20

const maxImageDownloadAttempts = 3

// errBodyTooLarge is a reply past its bound: a ProtocolError, so a call
// that is not idempotent ends without a retry.
func errBodyTooLarge(limit int64) error {
	return &app.ProtocolError{
		Class:   domain.FailUnavailable,
		Message: fmt.Sprintf("protocol: response body exceeds %d MiB limit", limit>>20),
	}
}

// ReadBounded reads r whole, failing once it passes limit bytes.
func ReadBounded(r io.Reader, limit int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errBodyTooLarge(limit)
	}
	return b, nil
}

// ReadWholeReply replaces raw's body, bounded by its transport, by its bytes read
// in full, so decoding a large reply never refills its buffer from the
// network: encoding/json reads a value again from its start on each refill,
// which a large inline image arriving in small pieces makes quadratic. A
// read error other than the bound comes back after the bytes read, where
// the decoder met it before.
func ReadWholeReply(raw *http.Response) error {
	b, err := io.ReadAll(raw.Body)
	if cerr := raw.Body.Close(); cerr != nil && err == nil {
		err = cerr
	}
	var pe *app.ProtocolError
	if errors.As(err, &pe) {
		return err
	}
	var rest io.Reader = bytes.NewReader(b)
	if err != nil {
		rest = io.MultiReader(rest, failingReader{err})
	}
	raw.Body = io.NopCloser(rest)
	return nil
}

type failingReader struct{ err error }

func (r failingReader) Read([]byte) (int, error) { return 0, r.err }

// BoundedClient is hc with every response body bounded to limit bytes; hc
// itself when it has no transport of its own to wrap.
func BoundedClient(hc *http.Client, limit int64) *http.Client {
	if hc == nil || hc.Transport == nil {
		return hc
	}
	c := *hc
	c.Transport = &boundedBodyTransport{base: hc.Transport, limit: limit}
	return &c
}

// NewBoundedReadCloser wraps rc so any read past limit fails with a ProtocolError.
func NewBoundedReadCloser(rc io.ReadCloser, limit int64) io.ReadCloser {
	return &boundedReadCloser{rc: rc, limit: limit, remain: limit}
}

type boundedBodyTransport struct {
	base  http.RoundTripper
	limit int64
}

func (t *boundedBodyTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := t.base.RoundTrip(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	resp.Body = &boundedReadCloser{rc: resp.Body, limit: t.limit, remain: t.limit}
	return resp, nil
}

// boundedReadCloser fails a read that takes the body past its limit.
type boundedReadCloser struct {
	rc            io.ReadCloser
	limit, remain int64
}

func (b *boundedReadCloser) Read(p []byte) (int, error) {
	if b.remain < 0 {
		return 0, errBodyTooLarge(b.limit)
	}
	if int64(len(p)) > b.remain+1 {
		p = p[:b.remain+1]
	}
	n, err := b.rc.Read(p)
	b.remain -= int64(n)
	if b.remain < 0 {
		return 0, errBodyTooLarge(b.limit)
	}
	return n, err
}

func (b *boundedReadCloser) Close() error { return b.rc.Close() }

// IsHTTPURL reports whether s starts with http:// or https://.
func IsHTTPURL(s string) bool {
	return strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://")
}

// BatchImageLimit returns the maximum number of images accepted from one
// response: max(1, requested N), capped by the model's declared MaxN.
func BatchImageLimit(cfg app.ModelConfig) int {
	n := max(1, cfg.ImageParams.N)
	if cfg.Caps.Image != nil && cfg.Caps.Image.MaxN > 0 && n > cfg.Caps.Image.MaxN {
		n = cfg.Caps.Image.MaxN
	}
	return n
}

// WithUsageError wraps err with usage when usage is non-nil and err does
// not already carry an app.UsageError.
func WithUsageError(usage *llm.TokenUsage, err error) error {
	if err == nil || usage == nil {
		return err
	}
	var existing *app.UsageError
	if errors.As(err, &existing) {
		return err
	}
	return &app.UsageError{Usage: *usage, Err: err}
}

// DecodeAndVerifyUpstreamImage decodes raw base64 or a base64 data URI, bounds
// decoded size to 16 MiB, and names its format by kernel.SniffImage, the one
// check an inline image gets: later layers store it under this MIME.
func DecodeAndVerifyUpstreamImage(raw string) (decoded []byte, mime, cleanB64 string, err error) {
	_, b64, ok := SplitDataURI(raw)
	if !ok {
		b64 = raw
	}
	b64 = strings.TrimSpace(b64)
	if kernel.Base64DecodedLen(b64) > egress.MaxPublicImageBytes {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream image exceeds 16 MiB limit"}
	}
	decoded, err = base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream returned invalid base64 image"}
	}
	if len(decoded) > egress.MaxPublicImageBytes {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream image exceeds 16 MiB limit"}
	}
	mime = kernel.SniffImage(decoded)
	if mime == "" {
		return nil, "", "", &app.ProtocolError{Class: domain.FailUnavailable, Message: "upstream returned non-image payload"}
	}
	return decoded, mime, b64, nil
}

// FetchImageWithRetry downloads a temporary image URL. The download checks
// the bytes with kernel.SniffImage as inline data is checked, so its MIME
// is taken as is.
func FetchImageWithRetry(ctx context.Context, fetch func(context.Context, string) ([]byte, string, error), rawURL string) ([]byte, string, error) {
	if fetch == nil {
		return nil, "", &app.ProtocolError{
			Class:   domain.FailUnavailable,
			Message: "protocol: public image downloader is unavailable for this location; inline image data required",
		}
	}
	var lastErr error
	for try := 0; try < maxImageDownloadAttempts; try++ {
		data, mime, err := fetch(ctx, rawURL)
		if err == nil {
			return data, mime, nil
		}
		lastErr = err
		if !isRetryableDownloadErr(ctx, err) {
			break
		}
	}
	return nil, "", lastErr
}

func isRetryableDownloadErr(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return false
	}
	if errors.Is(err, egress.ErrPublicImageTooLarge) ||
		errors.Is(err, egress.ErrPublicImageTooManyRedirects) ||
		errors.Is(err, egress.ErrPublicImageInvalidType) {
		return false
	}
	var ee *egress.Error
	if errors.As(err, &ee) && (ee.Kind == egress.KindBlocked || ee.Kind == egress.KindNotReady) {
		return false
	}
	var se *egress.PublicDownloadStatusError
	if errors.As(err, &se) && se.Status >= 400 && se.Status < 500 {
		return false
	}
	return true
}

// SplitDataURI parses a base64 data URI into its MIME type and payload.
func SplitDataURI(s string) (mime, b64 string, ok bool) {
	if !strings.HasPrefix(s, "data:") {
		return "", "", false
	}
	const sep = ";base64,"
	i := strings.Index(s, sep)
	if i < 0 {
		return "", "", false
	}
	return s[len("data:"):i], s[i+len(sep):], true
}
