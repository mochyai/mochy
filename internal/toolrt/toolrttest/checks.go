//go:build darwin || linux

package toolrttest

import (
	"testing"

	"github.com/mochyai/mochy/internal/llm"
)

// CheckNeedsScope checks a plain tool's obligation: called without
// WithScope (outside the loop) it fails with an error and does nothing.
// sideEffects reports how many effects the tool has had so far.
func CheckNeedsScope(t *testing.T, tl llm.InvokableTool, argsJSON string, sideEffects func() int) {
	t.Helper()
	before := sideEffects()
	if _, err := tl.InvokableRun(testCtx(t), argsJSON); err == nil {
		t.Fatal("InvokableRun without WithScope succeeded")
	}
	if got := sideEffects(); got != before {
		t.Fatalf("InvokableRun without WithScope had %d side effects", got-before)
	}
}
