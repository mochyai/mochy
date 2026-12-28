package tool

import "encoding/json"

// MaxDisplayBytes caps the encoded JSON size of one structured tool display
// payload value (not including its outer top-level key).
const MaxDisplayBytes = 32 << 10

// EncodedLen returns the JSON-encoded byte length of v and whether marshaling
// succeeded.
func EncodedLen(v any) (int, bool) {
	b, err := json.Marshal(v)
	if err != nil {
		return 0, false
	}
	return len(b), true
}

// FitDisplayPrefix returns the largest n in [0, total] for which makeVal(n)
// encodes within limit bytes. It checks total first so payloads that already
// fit only marshal once, then binary-searches [0, total-1].
func FitDisplayPrefix(total, limit int, makeVal func(n int) any) int {
	if total <= 0 || limit <= 0 {
		return 0
	}
	if n, ok := EncodedLen(makeVal(total)); ok && n <= limit {
		return total
	}
	lo, hi := 0, total-1
	for lo < hi {
		mid := lo + (hi-lo+1)/2
		if n, ok := EncodedLen(makeVal(mid)); ok && n <= limit {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// SetDisplay sets key=v in JSON object display (replacing non-object/null).
// Returns display unchanged on marshal error or if limit > 0 and len(vJSON) > limit.
func SetDisplay(display json.RawMessage, key string, v any, limit int) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		return display
	}
	if limit > 0 && len(b) > limit {
		return display
	}
	m := map[string]json.RawMessage{}
	if len(display) > 0 {
		if json.Unmarshal(display, &m) != nil || m == nil {
			m = map[string]json.RawMessage{}
		}
	}
	m[key] = b
	out, err := json.Marshal(m)
	if err != nil {
		return display
	}
	return out
}

// EncodeDisplay returns {"<key>": <v>}, or nil on marshal error or if
// limit > 0 and len(vJSON) > limit.
func EncodeDisplay(key string, v any, limit int) json.RawMessage {
	return SetDisplay(nil, key, v, limit)
}
