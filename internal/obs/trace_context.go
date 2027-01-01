package obs

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// TraceFlagSampled is the W3C Trace Context sampled flag bit.
const TraceFlagSampled uint8 = 0x01

const maxTraceParentLen = 512

// SpanContext identifies a trace and active span carried through context and
// W3C traceparent headers.
type SpanContext struct {
	TraceID string
	SpanID  string
	Flags   uint8
}

// Valid reports whether sc holds well-formed, non-zero W3C trace and span IDs.
func (sc SpanContext) Valid() bool {
	return isValidHexID(sc.TraceID, 32) && isValidHexID(sc.SpanID, 16)
}

// Sampled reports whether the W3C sampled bit is set.
func (sc SpanContext) Sampled() bool {
	return sc.Flags&TraceFlagSampled != 0
}

// Unsampled returns a copy of sc with the W3C sampled flag cleared, preserving
// TraceID and SpanID for log correlation while suppressing child span export.
func (sc SpanContext) Unsampled() SpanContext {
	sc.Flags &^= TraceFlagSampled
	return sc
}

type spanContextKey struct{}

// ParseTraceParent parses a W3C Trace Context Level 1 traceparent header value
// without allocating.
func ParseTraceParent(raw string) (SpanContext, bool) {
	s := strings.Trim(raw, " \t")
	if len(s) < 55 || len(s) > maxTraceParentLen {
		return SpanContext{}, false
	}
	if s[2] != '-' || s[35] != '-' || s[52] != '-' {
		return SpanContext{}, false
	}
	ver := s[0:2]
	if !isLowerHexLen(ver, 2) || ver == "ff" {
		return SpanContext{}, false
	}
	if ver == "00" {
		if len(s) != 55 {
			return SpanContext{}, false
		}
	} else if len(s) != 55 && s[55] != '-' {
		return SpanContext{}, false
	}
	traceID, spanID, flagsHex := s[3:35], s[36:52], s[53:55]
	if !isValidHexID(traceID, 32) || !isValidHexID(spanID, 16) || !isLowerHexLen(flagsHex, 2) {
		return SpanContext{}, false
	}
	flags := (hexNibble(flagsHex[0]) << 4) | hexNibble(flagsHex[1])
	return SpanContext{
		TraceID: traceID,
		SpanID:  spanID,
		Flags:   flags,
	}, true
}

// FormatTraceParent formats sc as a W3C version 00 traceparent value, or ""
// when sc is invalid.
func FormatTraceParent(sc SpanContext) string {
	if !sc.Valid() {
		return ""
	}
	return "00-" + sc.TraceID + "-" + sc.SpanID + "-" + hex2(sc.Flags)
}

// WithSpanContext attaches sc to ctx. An invalid SpanContext is a no-op.
func WithSpanContext(ctx context.Context, sc SpanContext) context.Context {
	if !sc.Valid() {
		return ctx
	}
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, spanContextKey{}, sc)
}

// WithRemoteTraceParent parses raw and attaches the resulting remote
// SpanContext to ctx. Invalid or empty input returns ctx unchanged.
func WithRemoteTraceParent(ctx context.Context, raw string) context.Context {
	if sc, ok := ParseTraceParent(raw); ok {
		return WithSpanContext(ctx, sc)
	}
	return ctx
}

// SpanContextOf returns the active SpanContext carried by ctx, or the zero
// value if none is present.
func SpanContextOf(ctx context.Context) SpanContext {
	if ctx == nil {
		return SpanContext{}
	}
	sc, _ := ctx.Value(spanContextKey{}).(SpanContext)
	return sc
}

// TraceParentOf formats the active SpanContext in ctx as a W3C traceparent
// header value, or "" if ctx carries no valid SpanContext.
func TraceParentOf(ctx context.Context) string {
	return FormatTraceParent(SpanContextOf(ctx))
}

const hexDigits = "0123456789abcdef"

func hex2(b uint8) string {
	return string([]byte{hexDigits[b>>4], hexDigits[b&0x0f]})
}

func hexNibble(b byte) uint8 {
	if b <= '9' {
		return b - '0'
	}
	return b - 'a' + 10
}

func isLowerHexLen(s string, wantLen int) bool {
	if len(s) != wantLen {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isValidHexID(s string, wantLen int) bool {
	if !isLowerHexLen(s, wantLen) {
		return false
	}
	for i := range len(s) {
		if s[i] != '0' {
			return true
		}
	}
	return false
}

func mintHexID(n int) string {
	buf := make([]byte, n)
	for {
		if _, err := rand.Read(buf); err != nil {
			panic("obs: crypto/rand read failed: " + err.Error())
		}
		for _, b := range buf {
			if b != 0 {
				return hex.EncodeToString(buf)
			}
		}
	}
}

// truncateUTF8 returns a prefix of s of at most maxBytes bytes without
// splitting a multi-byte UTF-8 rune.
func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := 0
	for i := range s {
		if i > maxBytes {
			break
		}
		cut = i
	}
	return s[:cut]
}
