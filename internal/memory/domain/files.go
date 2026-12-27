package domain

import (
	"fmt"
	"unicode/utf8"
)

// TruncateBytes keeps s within about budget bytes, cutting its middle and
// saying how many characters were cut.
func TruncateBytes(s string, budget int) string {
	if len(s) <= budget {
		return s
	}
	left, right := floorBoundary(s, budget/2), ceilBoundary(s, len(s)-(budget-budget/2))
	return s[:left] + fmt.Sprintf("…%d chars truncated…", utf8.RuneCountInString(s[left:right])) + s[right:]
}

func floorBoundary(s string, n int) int {
	n = min(n, len(s))
	for n > 0 && n < len(s) && !utf8.RuneStart(s[n]) {
		n--
	}
	return n
}

func ceilBoundary(s string, n int) int {
	n = max(0, min(n, len(s)))
	for n < len(s) && !utf8.RuneStart(s[n]) {
		n++
	}
	return n
}
