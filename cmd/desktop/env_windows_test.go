//go:build windows

package main

import (
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
)

// useStubShell is a no-op on Windows, where LoginEnv inherits the user's
// process environment directly without spawning a login shell.
func useStubShell(*testing.T) {}

// On Windows, loginEnv + localMachine runs commands with the user's inherited
// environment while stripping MOCHY_* variables case-insensitively.
func TestRunHeadlessWindowsLocalMachineExec(t *testing.T) {
	t.Setenv("MOCHY_SECRET_TEST", "hidden-upper")
	t.Setenv("mochy_lower_secret", "hidden-lower")
	t.Setenv("DESKTOP_WIN_PASS_CHECK", "visible-value")

	w := openLocalWorld(t, loginEnv(t.Context()))
	out, exit := runLocalCmd(t, w, "k-win-env", execenv.Cmd{
		Argv: []string{"cmd.exe", "/c", "echo %DESKTOP_WIN_PASS_CHECK%:%MOCHY_SECRET_TEST%:%mochy_lower_secret%"},
	})
	got := strings.TrimSpace(string(out))
	if exit.Code != 0 {
		t.Fatalf("cmd exit = %+v out = %q", exit, got)
	}
	if !strings.Contains(got, "visible-value") {
		t.Fatalf("expected inherited user variable in %q", got)
	}
	if strings.Contains(got, "hidden-upper") || strings.Contains(got, "hidden-lower") {
		t.Fatalf("MOCHY_* variable leaked into local machine output: %q", got)
	}
}
