//go:build darwin || linux || windows

package main

import (
	"context"
	"fmt"
	"os"
	"sync"

	"github.com/mochyai/mochy/internal/machine/hostexec"
)

// localExecEnv is the resolved shell and user environment for the local host
// executor. Discovering the shell once and passing it to both LoginEnv and
// hostexec.Config.Shell keeps capture and execution on the exact same shell
// even when $SHELL is unset or stale.
type localExecEnv struct {
	shell string
	env   []string
}

// loginEnv discovers the user's shell once, starts reading the environment its
// login profile sets up, and returns a wait for both. A launch from the dock
// or the app menu starts with the session's bare environment, a PATH without
// the package managers, version managers and directories the user's shell
// profile adds, so commands the agent runs would not find the user's tools.
// When the login probe fails or times out, the environment is this process's
// own, and the log says why.
func loginEnv(ctx context.Context) func() localExecEnv {
	ch := make(chan localExecEnv, 1)
	go func() {
		sh := hostexec.DiscoverShell()
		env, err := hostexec.LoginEnv(ctx, sh, os.Environ())
		if err != nil {
			fmt.Fprintf(stderr, "desktop: login shell environment: %v; commands get this process's environment\n", err)
		}
		ch <- localExecEnv{shell: sh, env: env}
	}()
	return sync.OnceValue(func() localExecEnv { return <-ch })
}
