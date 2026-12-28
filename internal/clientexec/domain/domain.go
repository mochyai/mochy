// Package domain holds the pure value types, limits, and validation rules for
// browser-based model request execution (client executors).
package domain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
)

type (
	// ExecutorID identifies one browser WebSocket connection's lease.
	ExecutorID string
	// InstanceID identifies one browser tab's session-scoped executor instance.
	InstanceID string
	// CallID is a canonical RFC 4122 UUID v4 identifying one relayed HTTP call.
	CallID string
	// SealedHeaders holds AEAD-encrypted HTTP request headers for cross-replica relay.
	SealedHeaders []byte
)

const (
	// LeaseTTL is the server-side validity window for a browser executor lease.
	LeaseTTL = 90 * time.Second
	// MaxConcurrency is the default per-connection concurrent request limit
	// advertised in the ready handshake.
	MaxConcurrency = 64
	// MaxChunkBytes is the binary body frame payload ceiling (64 KiB).
	MaxChunkBytes = 65_536
	// MaxRequestBodyBytes matches the browser executor's 16 MiB body cap.
	MaxRequestBodyBytes = 16 << 20
	// MaxHeaderBytes caps serialized request header size for relayed calls.
	MaxHeaderBytes = 64 << 10
	// RelayMaxDuration is the default upper bound when a caller provides no deadline.
	RelayMaxDuration = 10 * time.Minute
)

// CallState tracks the lifecycle of a persisted cross-replica relay call.
type CallState string

const (
	CallPending    CallState = "pending"
	CallDispatched CallState = "dispatched"
	CallStreaming  CallState = "streaming"
	CallDone       CallState = "done"
	CallFailed     CallState = "failed"
	CallCanceled   CallState = "canceled"
)

// Terminal reports whether s is a final call state.
func (s CallState) Terminal() bool {
	return s == CallDone || s == CallFailed || s == CallCanceled
}

var (
	ErrNoExecutor       = errors.New("clientexec: no active browser executor")
	ErrExecutorNotFound = errors.New("clientexec: executor lease not found")
	ErrInvalidRequest   = errors.New("clientexec: invalid request")
	ErrExecutorBusy     = errors.New("clientexec: browser executor busy")
	ErrExecutorClosed   = errors.New("clientexec: browser executor disconnected")
	ErrMixedContent     = errors.New("clientexec: browser target requires https or loopback http")
	ErrForbiddenOrigin  = errors.New("clientexec: origin not allowed")
)

// Lease is one registered browser executor connection.
type Lease struct {
	ExecutorID ExecutorID
	Owner      kernel.OwnerID
	InstanceID InstanceID
	Holder     string
	ExpiresAt  time.Time
	CreatedAt  time.Time
}

// CallSpec describes a single upstream HTTP call executed by a browser tab.
type CallSpec struct {
	Method         string
	URL            string
	AllowedBaseURL string
	Header         http.Header
	Body           []byte
	Timeout        time.Duration
}

// StoredCall is the persisted representation of a cross-replica call.
type StoredCall struct {
	ID             CallID
	ExecutorID     ExecutorID
	Owner          kernel.OwnerID
	Method         string
	URL            string
	AllowedBaseURL string
	SealedHeaders  SealedHeaders
	Body           []byte
	TimeoutMs      int64
	State          CallState
	StatusCode     int
	RespHeader     http.Header
	ErrCode        string
	ErrMessage     string
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// ResponseChunk is one ordered binary chunk of a cross-replica response stream.
type ResponseChunk struct {
	Seq  int64
	Data []byte
}

// ResponseHead carries the upstream status code and headers returned by the browser.
type ResponseHead struct {
	Status int
	Header http.Header
}

// RelayError classifies a browser relay failure so egress can decide whether
// the request may have reached upstream.
type RelayError struct {
	Code         string
	Message      string
	Sent         bool
	Busy         bool
	Timeout      bool
	NoExecutor   bool
	ExecutorLost bool
}

func (e *RelayError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("clientexec: %s: %s", e.Code, e.Message)
	}
	return "clientexec: " + e.Code
}

// NewUUID generates a random RFC 4122 version 4 UUID string.
func NewUUID() (string, error) {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return FormatUUID(b), nil
}

// FormatUUID formats 16 raw UUID bytes as lowercase canonical hyphenated hex.
func FormatUUID(b [16]byte) string {
	var dst [36]byte
	hex.Encode(dst[0:8], b[0:4])
	dst[8] = '-'
	hex.Encode(dst[9:13], b[4:6])
	dst[13] = '-'
	hex.Encode(dst[14:18], b[6:8])
	dst[18] = '-'
	hex.Encode(dst[19:23], b[8:10])
	dst[23] = '-'
	hex.Encode(dst[24:36], b[10:16])
	return string(dst[:])
}

// ParseUUID parses a canonical 36-char or 32-char hex UUID into 16 raw bytes.
func ParseUUID(raw string) ([16]byte, bool) {
	var out [16]byte
	clean := strings.ReplaceAll(strings.TrimSpace(raw), "-", "")
	if len(clean) != 32 {
		return out, false
	}
	n, err := hex.Decode(out[:], []byte(clean))
	return out, err == nil && n == 16
}

// IsLoopbackHost reports whether host is localhost or a loopback IP address.
func IsLoopbackHost(host string) bool {
	h := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ValidateTarget checks that targetURL is allowed under allowedBaseURL with the
// same origin, scheme (https or loopback http), no userinfo, and path prefix
// rules enforced by the browser executor.
func ValidateTarget(targetURL, allowedBaseURL string) error {
	target, err := url.Parse(targetURL)
	if err != nil || target.Host == "" || target.User != nil {
		return fmt.Errorf("%w: invalid target url", ErrInvalidRequest)
	}
	base, err := url.Parse(allowedBaseURL)
	if err != nil || base.Host == "" || base.User != nil {
		return fmt.Errorf("%w: invalid allowed base url", ErrInvalidRequest)
	}
	if !strings.EqualFold(target.Scheme, base.Scheme) || !strings.EqualFold(target.Host, base.Host) {
		return fmt.Errorf("%w: target outside allowed origin", ErrInvalidRequest)
	}
	scheme := strings.ToLower(target.Scheme)
	if scheme != "https" && !(scheme == "http" && IsLoopbackHost(target.Hostname())) {
		return ErrMixedContent
	}
	if !pathWithinBase(target.Path, base.Path) {
		return fmt.Errorf("%w: target path outside allowed base", ErrInvalidRequest)
	}
	return nil
}

func pathWithinBase(pathname, basePathname string) bool {
	base := strings.TrimRight(basePathname, "/")
	if base == "" {
		return strings.HasPrefix(pathname, "/") || pathname == ""
	}
	return pathname == base || strings.HasPrefix(pathname, base+"/")
}

// ValidateOrigin checks whether origin matches one of the configured allowed
// origins (exact scheme + host comparison).
func ValidateOrigin(origin string, allowed []string) bool {
	u, err := parseStrictOrigin(origin)
	if err != nil {
		return false
	}
	for _, entry := range allowed {
		a, err := parseStrictOrigin(entry)
		if err != nil {
			continue
		}
		if strings.EqualFold(u.Scheme, a.Scheme) && strings.EqualFold(u.Host, a.Host) {
			return true
		}
	}
	return false
}

func parseStrictOrigin(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, err
	}
	if (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return nil, ErrForbiddenOrigin
	}
	return u, nil
}
