package app

import (
	"fmt"
	"strings"
	"testing"

	envapp "github.com/mochyai/mochy/internal/environment/app"
)

func TestSandboxLockedDisplay(t *testing.T) {
	out := errorOutcome(fmt.Errorf("open: %w", envapp.ErrSandboxLocked))
	if text := resultText(out.Result); !strings.Contains(text, "ask the user to enable cloud sandbox access") || strings.Contains(text, envapp.ErrSandboxLocked.Error()) {
		t.Fatal(text)
	}
	if !out.IsError || string(out.Display) != `{"sandbox_locked":true}` {
		t.Fatal(out)
	}
}
