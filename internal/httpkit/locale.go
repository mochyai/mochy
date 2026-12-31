package httpkit

import (
	"regexp"
	"strconv"
	"strings"
)

// A malformed weight must not silently become the default weight of 1.
var languageWeight = regexp.MustCompile(`^(0(\.[0-9]{0,3})?|1(\.0{0,3})?)$`)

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
			key, value, ok := strings.Cut(params, "=")
			value = strings.TrimSpace(value)
			if !ok || !strings.EqualFold(strings.TrimSpace(key), "q") || !languageWeight.MatchString(value) {
				continue
			}
			weight, err := strconv.ParseFloat(value, 64)
			if err != nil {
				continue
			}
			q = weight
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
