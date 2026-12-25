package domain

import (
	"bytes"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/mochyai/mochy/internal/msg/redact"
)

// safeHeaders are the response headers a recording keeps: an allowlist, so
// a header nobody thought of is never stored.
var safeHeaders = []string{"Content-Type", "Content-Encoding", "Retry-After", "X-Request-Id"}

// SafeHeaders is h with only the safe headers.
func SafeHeaders(h http.Header) http.Header {
	out := http.Header{}
	for _, name := range safeHeaders {
		if v := h.Values(name); len(v) > 0 {
			out[name] = v
		}
	}
	return out
}

const redactedPlaceholder = "[REDACTED_SECRET]"

// sensitiveMetaKeys are HTTP headers and credential field names whose string
// values are always replaced before persisting captured payloads. Numeric
// counters (such as prompt_tokens or token_count) are left untouched.
var sensitiveMetaKeys = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
	"x-api-key":           true,
	"x-auth-token":        true,
	"x-goog-api-key":      true,
	"x-csrf-token":        true,
	"x-xsrf-token":        true,
	"api-key":             true,
	"api_key":             true,
	"apikey":              true,
	"access_token":        true,
	"refresh_token":       true,
	"id_token":            true,
	"token":               true,
	"secret":              true,
	"client_secret":       true,
	"password":            true,
	"private_key":         true,
}

// RedactText redacts secret tokens and signed URL parameters in text.
func RedactText(s string) string {
	return redact.Secrets(s)
}

// RedactPreview redacts complete and truncated secrets in summary preview text.
func RedactPreview(s string) string {
	return redact.TruncatedPreview(s)
}

// RedactEvents returns a copy of events with secret tokens and sensitive
// headers redacted from event bodies and metadata before persistence.
func RedactEvents(events []Event) []Event {
	if len(events) == 0 {
		return events
	}
	out := make([]Event, len(events))
	copy(out, events)
	for i := range out {
		if len(out[i].Body) > 0 {
			orig := string(out[i].Body)
			if cleaned := redact.Secrets(orig); cleaned != orig {
				out[i].Body = []byte(cleaned)
			}
		}
		if len(out[i].Meta) > 0 {
			out[i].Meta = redactMeta(out[i].Meta)
		}
	}
	return out
}

func redactMeta(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return raw
	}
	var v any
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		orig := string(raw)
		if cleaned := redact.Secrets(orig); cleaned != orig {
			return json.RawMessage(cleaned)
		}
		return raw
	}
	redacted, changed := redactJSONValue(v, false)
	if !changed {
		return raw
	}
	encoded, err := json.Marshal(redacted)
	if err != nil {
		return raw
	}
	return encoded
}

func redactJSONValue(v any, forceString bool) (any, bool) {
	switch val := v.(type) {
	case string:
		if forceString {
			if val == "" || val == redactedPlaceholder {
				return val, false
			}
			return redactedPlaceholder, true
		}
		cleaned := redact.Secrets(val)
		if cleaned == val {
			return val, false
		}
		return cleaned, true
	case map[string]any:
		changed := false
		for k, elem := range val {
			force := forceString || sensitiveMetaKeys[strings.ToLower(strings.TrimSpace(k))]
			next, c := redactJSONValue(elem, force)
			if c {
				val[k] = next
				changed = true
			}
		}
		return val, changed
	case []any:
		changed := false
		for i, elem := range val {
			next, c := redactJSONValue(elem, forceString)
			if c {
				val[i] = next
				changed = true
			}
		}
		return val, changed
	default:
		return v, false
	}
}
