// Package a plants multi-return error discard cases.
// Each line expected to be reported has MUST_REPORT in the comment on the line
// immediately above it (so the assignment line itself has no justification comment).
package a

import (
	"errors"
	"io"
	"strings"
)

type customErr struct{}

func (customErr) Error() string { return "custom" }

func pair() (int, error)           { return 0, nil }
func errFirst() (error, int)       { return nil, 0 }
func customPair() (int, customErr) { return 0, customErr{} }
func singleErr() error             { return nil }
func Close() error                 { return nil }
func Encode() (int, error)         { return 0, nil }
func commaOk() (error, bool)       { return nil, false }

var (
	// MUST_REPORT
	valSpec, _   = pair()
	valSpecOK, _ = pair() // justified on same line
)

func cases(m map[string]int, x any, ch chan int) {
	// Single-return is owned by rule_bare_discard, not barediscard:
	_ = singleErr()

	// MUST_REPORT
	v1, _ := pair()

	// MUST_REPORT
	_, v2 := errFirst()

	// MUST_REPORT
	v3, _ := customPair()

	// MUST_REPORT
	_, _ = singleErr(), singleErr()

	// MUST_REPORT
	v4, _ := Encode()

	// Exempted: Close on multiple RHS
	_, _ = Close(), Close()

	// Exempted: justified with same-line comment
	v5, _ := pair() // infallible by construction

	// Not reported: non-error comma-ok patterns
	v6, _ := m["k"]
	v7, _ := x.(string)
	v8, _ := <-ch
	v9, _, _ := strings.Cut("a:b", ":")
	_, ok := commaOk()
	_, ok2 := errors.AsType[*customErr](nil)

	_, _, _, _, _, _, _, _, _, _, _, _, _ = v1, v2, v3, v4, v5, v6, v7, v8, v9, ok, ok2, valSpec, valSpecOK
	_ = io.EOF
}
