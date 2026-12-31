// Package domain holds the pure value types, limits, and validation rules for
// browser-based model request execution (client executors).
package domain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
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
	// DefaultMaxSessionsPerOwner bounds simultaneous live browser executor
	// sessions per owner when RateLimits.MaxSessionsPerOwner is unset.
	DefaultMaxSessionsPerOwner = 16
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
	// CallRetention is how long terminal cross-replica calls and bodies are kept
	// before PurgeExpired removes them.
	CallRetention = 15 * time.Minute
)

// LeaseKey returns the store.Leases key that fences executor id's session and
// cross-replica call writes.
func LeaseKey(id ExecutorID) string {
	return "clientexec/" + string(id)
}

// RateLimits configures per-owner rate and session limits for browser
// executors. A zero or negative per-minute limit disables that check; a zero
// or negative MaxSessionsPerOwner defaults to DefaultMaxSessionsPerOwner.
type RateLimits struct {
	ConnectsPerMinute      int
	LeasesPerMinute        int
	RequestsPerMinute      int
	MaxSessionsPerOwner    int
	TransferBytesPerMinute int64
}

// EffectiveMaxSessionsPerOwner returns MaxSessionsPerOwner or the default.
func (l RateLimits) EffectiveMaxSessionsPerOwner() int {
	if l.MaxSessionsPerOwner <= 0 {
		return DefaultMaxSessionsPerOwner
	}
	return l.MaxSessionsPerOwner
}

// CallState tracks the lifecycle of a persisted cross-replica relay call.
type CallState int

const (
	CallQueued CallState = iota + 1
	CallDispatched
	CallStreaming
	CallEnded
)

// Terminal reports whether s is a final call state.
func (s CallState) Terminal() bool {
	return s == CallEnded
}

// CallOutcome records why a persisted cross-replica call reached CallEnded.
type CallOutcome int

const (
	OutcomeNone CallOutcome = iota
	OutcomeOK
	OutcomeFailed
	OutcomeCancelled
	OutcomeTimedOut
	OutcomeCallerLost
	OutcomeExecutorLost
	OutcomeAbandoned
)

var (
	ErrNoExecutor       = errors.New("clientexec: no active browser executor")
	ErrExecutorNotFound = errors.New("clientexec: executor lease not found")
	ErrInvalidRequest   = errors.New("clientexec: invalid request")
	ErrExecutorBusy     = errors.New("clientexec: browser executor busy")
	ErrExecutorClosed   = errors.New("clientexec: browser executor disconnected")
	ErrForbiddenOrigin  = errors.New("clientexec: origin not allowed")
	ErrTooManySessions  = errors.New("clientexec: too many active browser executor sessions")
	ErrRateLimited      = errors.New("clientexec: rate limit exceeded")
	ErrCallerLost       = errors.New("clientexec: caller lease lost")
	ErrDraining         = errors.New("clientexec: service is draining")
)

// Session is one registered browser executor connection fenced by store.Leases.
type Session struct {
	ExecutorID ExecutorID
	Owner      kernel.OwnerID
	InstanceID InstanceID
	Epoch      int64
	ExpiresAt  time.Time
	CreatedAt  time.Time
}

// LeaseRef returns the holder's fenced store.Leases reference for this session.
func (s Session) LeaseRef() kernel.LeaseRef {
	return kernel.LeaseRef{Key: LeaseKey(s.ExecutorID), Gen: s.Epoch}
}

// CallSpec describes a single upstream HTTP call executed by a browser tab.
type CallSpec struct {
	RequestID      kernel.RequestID
	Method         string
	URL            string
	AllowedBaseURL string
	Header         http.Header
	Body           []byte
	Timeout        time.Duration
	Caller         kernel.LeaseRef
	TimeoutCause   *atomic.Pointer[error]
}

// StoredCall is the persisted representation of a cross-replica call.
type StoredCall struct {
	ID              CallID
	ExecutorID      ExecutorID
	Owner           kernel.OwnerID
	Epoch           int64
	Caller          kernel.LeaseRef
	Method          string
	URL             string
	BoundURL        string
	SealedHeaders   SealedHeaders
	ReqBody         []byte
	Deadline        time.Time
	State           CallState
	Dispatched      bool
	CancelRequested bool
	StatusCode      int
	RespHeader      http.Header
	Outcome         CallOutcome
	ErrCode         string
	ErrMessage      string
	CreatedAt       time.Time
	EndedAt         time.Time
	Version         int64
}

// ResponseChunk is one ordered binary chunk of a cross-replica response stream.
type ResponseChunk struct {
	Seq  kernel.Seq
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
	CallerLost   bool
	RateLimited  bool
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

// ValidateOrigin checks whether origin matches one of the configured allowed
// origins (exact scheme + host comparison). Empty allowed always returns false.
func ValidateOrigin(origin string, allowed []string) bool {
	if len(allowed) == 0 {
		return false
	}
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
