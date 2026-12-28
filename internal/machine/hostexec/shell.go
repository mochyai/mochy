//go:build darwin || linux || windows

package hostexec

import (
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// processEnv makes commands behave without a human at the terminal: pagers
// print instead of waiting for keys and output stays free of colour
// (910e189 cmd/mochy/process.go:24-26). The locale stays the user's own:
// the old client set no LANG, so commands answer in the user's language.
var processEnv = []string{"TERM=dumb", "NO_COLOR=1", "PAGER=cat", "GIT_PAGER=cat", "GH_PAGER=cat"}

// commandEnv is the user's environment base (nil: this process's own),
// then processEnv, then the request's own entries; later entries win
// (910e189 process.go:94-95).
func commandEnv(base, env []string) []string {
	if base == nil {
		base = os.Environ()
	}
	out := append(slices.Clip(base), processEnv...)
	return append(out, env...)
}

// shellProbeTimeout bounds starting a candidate shell and running `exit 0`.
const shellProbeTimeout = 10 * time.Second

// DiscoverShell picks the shell scripts run in: on Unix the user's default
// shell, whatever it is, then bash, then sh; on Windows PowerShell 7, then
// Windows PowerShell, then cmd.exe. A candidate must start and run `exit 0`
// the way scripts will run (910e189 cmd/mochy/shell.go:14-56).
func DiscoverShell() string {
	return pickShell(shellCandidates(), probeShell, slog.Default())
}

func pickShell(candidates []string, probe func(string) error, logger *slog.Logger) string {
	seen := make(map[string]bool)
	for _, c := range candidates {
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		path, err := exec.LookPath(c)
		if err == nil {
			err = probe(path)
		}
		if err == nil {
			return path
		}
		logger.Warn("shell is unusable; trying the next one", "shell", c, "err", err)
	}
	return fallbackShell()
}

// probeShell runs `exit 0` in sh, the way scripts will run.
func probeShell(sh string) error {
	cmd := exec.Command(sh, scriptArgv(sh, "exit 0")[1:]...)
	cmd.Env = commandEnv(nil, nil)
	detach(cmd) // a profile must not grab this process's terminal
	if err := cmd.Start(); err != nil {
		return err
	}
	timer := time.AfterFunc(shellProbeTimeout, func() { _ = cmd.Process.Kill() }) // best-effort kill if probe hangs
	defer timer.Stop()
	return cmd.Wait()
}

// powerShellUTF8 makes PowerShell write UTF-8 whatever the console code
// page (910e189 cmd/mochy/shell.go:58-59).
const powerShellUTF8 = "try { [Console]::OutputEncoding = [System.Text.Encoding]::UTF8 } catch {}\n"

// scriptArgv runs script in shell, worded for its dialect: PowerShell
// takes -Command and loads its profile; cmd.exe takes the line as typed
// (Windows only); any other shell runs it with -c on the environment
// captured at host startup.
func scriptArgv(shell, script string) []string {
	if shellKind(shell) == "powershell" {
		return []string{shell, "-Command", powerShellUTF8 + script}
	}
	return nativeArgv(shell, script)
}

// shellKind names a shell's dialect from its file name.
func shellKind(shell string) string {
	switch strings.TrimSuffix(strings.ToLower(filepath.Base(shell)), ".exe") {
	case "pwsh", "powershell":
		return "powershell"
	case "cmd":
		return "cmd"
	}
	return "posix"
}

// argv is the command of a request: Argv as given, or Script in shell, the
// executor's own when empty.
func (e *Executor) argv(argv []string, script, shell string) ([]string, error) {
	switch {
	case script != "" && len(argv) == 0:
		if shell == "" {
			shell = e.shell
		}
		return scriptArgv(shell, script), nil
	case script == "" && len(argv) > 0 && shell == "":
		return argv, nil
	}
	return nil, refuse(CodeInvalid, "a command needs exactly one of argv and script, and a shell only with a script")
}
