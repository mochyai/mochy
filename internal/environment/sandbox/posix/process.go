package posix

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

const (
	// PendingLimit is how long a claimed record may wait for its runner before
	// a reader seals it lost.
	PendingLimit = 15 * time.Second
	// MaxRead bounds one Process.Read chunk.
	MaxRead = 1 << 20
)

// DefaultProcessEnv returns a fresh copy of the non-interactive Linux process
// environment defaults.
func DefaultProcessEnv() []string {
	return []string{"TERM=dumb", "NO_COLOR=1", "PAGER=cat", "GIT_PAGER=cat", "GH_PAGER=cat", "LANG=C.UTF-8"}
}

// RecDir returns key's process record directory under RecBase.
func RecDir(key execenv.StartKey) string {
	sum := sha256.Sum256([]byte(key))
	return RecBase + "/" + hex.EncodeToString(sum[:16])
}

// BoolFlag formats b as "1" or "0" for shell script arguments.
func BoolFlag(b bool) string {
	if b {
		return "1"
	}
	return "0"
}

// ValidateCmd checks stdin and rotation invariants shared by sandbox providers.
func ValidateCmd(provider string, c execenv.Cmd) error {
	if len(c.Stdin) > execenv.MaxStdin || c.TTY && len(c.Stdin) > 0 {
		return fmt.Errorf("%s: stdin is %d bytes, over %d or on a terminal", provider, len(c.Stdin), execenv.MaxStdin)
	}
	if c.Keep < 0 || c.TTY && c.Keep > 0 {
		return fmt.Errorf("%s: keep %d is negative or on a terminal", provider, c.Keep)
	}
	return nil
}

// ResolveArgv converts c into an argv slice using shell when c.Script is set.
func ResolveArgv(provider, shell string, c execenv.Cmd) ([]string, error) {
	switch {
	case len(c.Argv) > 0 && c.Script == "":
		return c.Argv, nil
	case len(c.Argv) > 0 || c.Script == "":
		return nil, fmt.Errorf("%s: a command is exactly one of Argv and Script", provider)
	}
	if c.Shell != "" {
		shell = c.Shell
	}
	if shell == "" {
		return nil, fmt.Errorf("%w: the %s has no shell for a script", execenv.ErrUnsupported, provider)
	}
	return []string{shell, "-c", c.Script}, nil
}

// ResolveWorkDir resolves cmdDir relative to workDir preserving exact
// provider path concatenation semantics.
func ResolveWorkDir(workDir, cmdDir string) string {
	if cmdDir == "" {
		return workDir
	}
	if strings.HasPrefix(cmdDir, "/") {
		return cmdDir
	}
	return workDir + "/" + cmdDir
}

// KillGraceTenths converts a grace duration into ceiling tenths of a second.
func KillGraceTenths(grace time.Duration) string {
	if grace <= 0 {
		return "0"
	}
	return strconv.Itoa(int((grace-1)/(100*time.Millisecond) + 1))
}

// ClassifyKillOutput interprets stdout from KillScript, returning needsConfirm
// when the caller must confirm the runner ended.
func ClassifyKillOutput(provider string, key execenv.StartKey, stdout, stderr []byte) (needsConfirm bool, err error) {
	switch out := strings.TrimSpace(string(stdout)); out {
	case "fenced", "done":
		return false, nil
	case "killed", "none":
		return true, nil
	default:
		return false, fmt.Errorf("%s: kill %s: %q %s", provider, key, out, bytes.TrimSpace(stderr))
	}
}

// ClassifyStdinOutput interprets stdout from StdinScript for Process.Write.
func ClassifyStdinOutput(key execenv.StartKey, stdout []byte) error {
	switch strings.TrimSpace(string(stdout)) {
	case "gone":
		return fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
	case "sealed":
		return nil
	case "pipe":
		return execenv.ErrStdinClosed
	default:
		return fmt.Errorf("%w: the terminal of %s is held by another process", execenv.ErrUnavailable, key)
	}
}

// PollWait computes the wait budget for one poll under ctx using clock.Now().
func PollWait(ctx context.Context, clock kernel.Clock, maxWait time.Duration) (time.Duration, bool) {
	wait := maxWait
	if dl, ok := ctx.Deadline(); ok {
		left := dl.Sub(clock.Now()) - 150*time.Millisecond
		if left < 20*time.Millisecond {
			return 0, false
		}
		wait = min(wait, left)
	}
	return wait, true
}

// Polled is one parsed reply from PollScript.
type Polled struct {
	Kind byte // x, l, a sealed; r more output; w nothing new
	Code int
	Size int64
	Exec string
	From int64 // where Data starts: past off when off was rotated away
	Data []byte
}

// Sealed reports whether the process record has a terminal exit seal.
func (x Polled) Sealed() bool { return x.Kind == 'x' || x.Kind == 'l' || x.Kind == 'a' }

// Exit converts a sealed Polled record into an execenv.Exit.
func (x Polled) Exit() execenv.Exit {
	switch x.Kind {
	case 'l':
		return execenv.Exit{Lost: true}
	case 'a':
		return execenv.Exit{Aborted: true}
	default:
		return ExitFromCode(x.Code)
	}
}

// ParsePollReply strictly validates the header and payload emitted by PollScript.
func ParsePollReply(provider string, key execenv.StartKey, off int64, maxBytes int, stdout, stderr []byte) (Polled, error) {
	head, body, hasNL := bytes.Cut(stdout, []byte{'\n'})
	if !hasNL {
		return Polled{}, fmt.Errorf("%s: poll %s: unterminated header %q %s", provider, key, head, bytes.TrimSpace(stderr))
	}
	f := strings.Fields(string(head))
	switch {
	case len(f) == 1 && f[0] == "gone":
		return Polled{}, fmt.Errorf("%w: key %s", execenv.ErrNotFound, key)
	case len(f) == 2 && f[0] == "bad":
		return Polled{}, fmt.Errorf("%s: read %s at %d past %s bytes", provider, key, off, f[1])
	case len(f) != 6 || len(f[0]) != 1:
		return Polled{}, fmt.Errorf("%s: poll %s: %q %s", provider, key, head, bytes.TrimSpace(stderr))
	}
	kind := f[0][0]
	switch kind {
	case 'x', 'l', 'a', 'r', 'w':
	default:
		return Polled{}, fmt.Errorf("%s: poll %s: unknown kind %q", provider, key, f[0])
	}
	code, err1 := strconv.Atoi(f[1])
	size, err2 := strconv.ParseInt(f[2], 10, 64)
	n, err3 := strconv.Atoi(f[4])
	from, err4 := strconv.ParseInt(f[5], 10, 64)
	if err := errors.Join(err1, err2, err3, err4); err != nil {
		return Polled{}, fmt.Errorf("%s: poll %s: malformed header %q: %w", provider, key, head, err)
	}
	if size < 0 || from < off || from > size {
		return Polled{}, fmt.Errorf("%s: poll %s at %d: invalid bounds size=%d from=%d", provider, key, off, size, from)
	}
	if n < 0 || n > maxBytes || n != len(body) || int64(n) > size-from {
		return Polled{}, fmt.Errorf("%s: poll %s: %d bytes, header says %d (max=%d rem=%d)", provider, key, len(body), n, maxBytes, size-from)
	}
	return Polled{Kind: kind, Code: code, Size: size, Exec: f[3], From: from, Data: body}, nil
}

// linuxSignals names standard Linux signal numbers; the server may run on
// another OS, so its own syscall table does not apply.
var linuxSignals = map[int]string{
	1: "HUP", 2: "INT", 3: "QUIT", 4: "ILL", 5: "TRAP", 6: "ABRT", 7: "BUS", 8: "FPE",
	9: "KILL", 10: "USR1", 11: "SEGV", 12: "USR2", 13: "PIPE", 14: "ALRM", 15: "TERM", 16: "STKFLT", 17: "CHLD",
	18: "CONT", 19: "STOP", 20: "TSTP", 21: "TTIN", 22: "TTOU", 23: "URG", 24: "XCPU", 25: "XFSZ", 26: "VTALRM",
	27: "PROF", 28: "WINCH", 29: "IO", 30: "PWR", 31: "SYS",
}

// SignalName maps a Linux signal number onto its short name (without "SIG").
func SignalName(n int) string {
	if s, ok := linuxSignals[n]; ok {
		return s
	}
	return strconv.Itoa(n)
}

// ExitFromCode converts a POSIX shell exit code into execenv.Exit, treating
// 129..192 (128+1..128+64, covering Linux SIGRTMAX) as signal termination.
func ExitFromCode(code int) execenv.Exit {
	if code > 128 && code <= 128+64 {
		return execenv.Exit{Code: -1, Signal: SignalName(code - 128)}
	}
	return execenv.Exit{Code: code}
}
