// Package redact provides stateless secret redaction for conversation text
// and tool outputs before they are shared across sessions.
package redact

import (
	"regexp"
	"strings"
)

var secretPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i:\bBearer)[ \t]+[A-Za-z0-9._~+/-]{16,}=*`),
	regexp.MustCompile(`sk-[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
	regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret|password)\b(["']?\s*[:=]\s*["']?)[^\s"',}\]]{8,}`),
	regexp.MustCompile(`\bsk-(?:proj|ant|svcacct|admin)-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]{35}`),
}

var sensitiveKeyPattern = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(api[_-]?keys?|tokens?|secrets?|passwords?)(?:$|[^a-z0-9])`)

// IsSensitiveKey reports whether a structured field/map key names a secret
// credential (for example api_key, token, secret, password). Matching is
// intentionally conservative (keys like token_count or secret_name also match).
func IsSensitiveKey(key string) bool {
	return sensitiveKeyPattern.MatchString(key)
}

// truncatedTailPatterns match secret prefixes cut off right at the end of a
// pre-truncated preview (for example an activity projection truncated at 200
// runes before redaction).
var truncatedTailPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i:\bBearer)[ \t]+[A-Za-z0-9._~+/-]+$`),
	regexp.MustCompile(`sk-(?:(?:proj|ant|svcacct|admin)-)?[A-Za-z0-9_-]+$`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]+$`),
	regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret|password)\b(["']?\s*[:=]\s*["']?)[^\s"',}\]]+$`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]+$`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]+$`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]+$`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]+$`),
}

var queryTokenPattern = regexp.MustCompile(`(?i)([?&](?:token|signature|x-amz-signature)=)[^&\s"'<>]+`)

// URLTokens redacts ?token=..., &Signature=..., and &X-Amz-Signature=... query
// values in URLs and log lines.
func URLTokens(text string) string {
	return queryTokenPattern.ReplaceAllString(text, "${1}[REDACTED]")
}

// Secrets replaces every secret-shaped token in text with [REDACTED_SECRET].
func Secrets(text string) string {
	text = URLTokens(text)
	for i, pattern := range secretPatterns {
		replacement := "[REDACTED_SECRET]"
		switch i {
		case 0:
			replacement = "Bearer " + replacement
		case 3:
			replacement = "${1}${2}" + replacement
		}
		text = pattern.ReplaceAllString(text, replacement)
	}
	return text
}

// TruncatedPreview redacts complete secrets and any partial secret prefix cut
// off right at the end of a pre-truncated preview or auto-title string
// (including strings truncated with a trailing "..." or "…").
func TruncatedPreview(text string) string {
	text = Secrets(text)
	suffix := ""
	switch {
	case strings.HasSuffix(text, "..."):
		text = strings.TrimSuffix(text, "...")
		suffix = "..."
	case strings.HasSuffix(text, "…"):
		text = strings.TrimSuffix(text, "…")
		suffix = "…"
	}
	for i, pattern := range truncatedTailPatterns {
		replacement := "[REDACTED_SECRET]"
		switch i {
		case 0:
			replacement = "Bearer " + replacement
		case 3:
			replacement = "${1}${2}" + replacement
		}
		text = pattern.ReplaceAllString(text, replacement)
	}
	return text + suffix
}

// potentialSecretTailPatterns match any unfinished secret prefix at the end of
// a streaming chunk (including right after a keyword delimiter such as
// "Bearer ", "sk-", or "password=") so chunked readers know to read ahead
// before truncating.
var potentialSecretTailPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i:\bBearer)[ \t]+[A-Za-z0-9._~+/-]*$`),
	regexp.MustCompile(`sk-(?:(?:proj|ant|svcacct|admin)-)?[A-Za-z0-9_-]*$`),
	regexp.MustCompile(`\bAKIA[0-9A-Z]*$`),
	regexp.MustCompile(`(?i)\b(api[_-]?key|token|secret|password)\b["']?\s*[:=]\s*["']?[^\s"',}\]]*$`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]*$`),
	regexp.MustCompile(`\bgithub_pat_[A-Za-z0-9_]*$`),
	regexp.MustCompile(`\bxox[abposr]-[A-Za-z0-9-]*$`),
	regexp.MustCompile(`\bAIza[0-9A-Za-z_-]*$`),
}

// EndsWithPotentialSecret reports whether text ends inside an unfinished token
// that could complete one of secretPatterns if more bytes follow (for example
// across streaming chunks). It walks back past the entire trailing token so
// long JWTs and API keys (>96 bytes) never lose their leading prefix.
func EndsWithPotentialSecret(text string) bool {
	if text == "" {
		return false
	}
	last := text[len(text)-1]
	if last == '\n' || last == '\r' {
		return false
	}
	lineStart := strings.LastIndexAny(text, "\n\r") + 1
	tokStart := len(text)
	for tokStart > lineStart {
		c := text[tokStart-1]
		if c == ' ' || c == '\t' || c == '"' || c == '\'' || c == ',' || c == '}' || c == ']' {
			break
		}
		tokStart--
	}
	// Include up to 64 bytes before the trailing token so prefixes like
	// "Bearer ", "api_key": ", or "password = " are always visible.
	prefixStart := max(lineStart, tokStart-64)
	tail := text[prefixStart:]
	const maxRegexTail = 8192
	if len(tail) <= maxRegexTail {
		for _, pat := range potentialSecretTailPatterns {
			if pat.MatchString(tail) {
				return true
			}
		}
		return false
	}
	// For very long tokens (>8 KiB), inspect the prefix + leading 64 bytes of
	// the token via regex, then verify the remaining token bytes match the
	// allowed character class of the matched pattern.
	headEnd := min(len(text), tokStart+64)
	head := text[prefixStart:headEnd]
	rest := text[headEnd:]
	for i, pat := range potentialSecretTailPatterns {
		if pat.MatchString(head) && validSecretTailRest(i, rest) {
			return true
		}
	}
	return false
}

func validSecretTailRest(patIdx int, rest string) bool {
	if patIdx == 3 {
		// Key-value pattern allows any non-delimiter byte, already verified by scan.
		return true
	}
	for i := range len(rest) {
		c := rest[i]
		var ok bool
		switch patIdx {
		case 0: // Bearer: [A-Za-z0-9._~+/-]
			ok = isAlphaNum(c) || c == '.' || c == '_' || c == '~' || c == '+' || c == '/' || c == '-'
		case 1, 7: // sk-, AIza: [A-Za-z0-9_-]
			ok = isAlphaNum(c) || c == '_' || c == '-'
		case 2: // AKIA: [0-9A-Z]
			ok = (c >= '0' && c <= '9') || (c >= 'A' && c <= 'Z')
		case 4: // gh[pousr]_: [A-Za-z0-9]
			ok = isAlphaNum(c)
		case 5: // github_pat_: [A-Za-z0-9_]
			ok = isAlphaNum(c) || c == '_'
		case 6: // xox: [A-Za-z0-9-]
			ok = isAlphaNum(c) || c == '-'
		}
		if !ok {
			return false
		}
	}
	return true
}

func isAlphaNum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}
