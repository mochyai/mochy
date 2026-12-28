package logicalclock_test

import (
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/kernel/logicalclock"
	tc "github.com/mochyai/mochy/internal/testkit/logicalclock"
)

func TestCompatAlias(t *testing.T) {
	t.Parallel()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var c *tc.Clock = logicalclock.New(t0)
	var alias *logicalclock.Clock = c
	if !alias.Now().Equal(t0) {
		t.Fatalf("Now() = %v, want %v", alias.Now(), t0)
	}
	t1 := t0.Add(time.Minute)
	alias.AdvanceTo(t1)
	if !c.Now().Equal(t1) {
		t.Fatalf("Now() after AdvanceTo = %v, want %v", c.Now(), t1)
	}
}
