package app

import (
	"testing"

	"github.com/mochyai/mochy/internal/tool"
)

func TestUpdatePlanTraits(t *testing.T) {
	t.Parallel()
	if got := updatePlan().Traits().ConcurrentSafe; got != tool.No {
		t.Fatalf("update_plan ConcurrentSafe = %v, want No", got)
	}
}
