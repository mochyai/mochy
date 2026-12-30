package domain

import (
	"strconv"
	"strings"
)

// ResolveAcceptLanguage parses an HTTP Accept-Language header using q-weights
// and returns the highest-priority supported UI locale ("zh-CN" or "en"), or
// "" when no valid language tag has q > 0. Both "-" and "_" subtag separators
// are accepted; non-zh languages resolve to "en", matching the frontend rule.
func ResolveAcceptLanguage(header string) string {
	bestLang := ""
	bestQ := -1.0
	for part := range strings.SplitSeq(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		tag, params, _ := strings.Cut(part, ";")
		tag = strings.ToLower(strings.TrimSpace(tag))
		if tag == "" || tag == "*" {
			continue
		}
		q := 1.0
		if params != "" {
			for param := range strings.SplitSeq(params, ";") {
				k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
				if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
					continue
				}
				if parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
					q = parsed
				}
			}
		}
		if q <= 0 {
			continue
		}
		primary, _, _ := strings.Cut(strings.ReplaceAll(tag, "_", "-"), "-")
		if !isAlphaPrimarySubtag(primary) {
			continue
		}
		if q > bestQ {
			bestQ = q
			if primary == "zh" {
				bestLang = "zh-CN"
			} else {
				bestLang = "en"
			}
		}
	}
	return bestLang
}

func isAlphaPrimarySubtag(s string) bool {
	if len(s) < 2 || len(s) > 3 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 'a' || s[i] > 'z' {
			return false
		}
	}
	return true
}
