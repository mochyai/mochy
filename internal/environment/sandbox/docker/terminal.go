package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/moby/moby/client"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
)

// terminalCleanupTimeout bounds stopping a terminal's shell.
const terminalCleanupTimeout = 5 * time.Second

// terminalMarker $1=marker $2...=argv records the shell's pid, then
// becomes it; the marker is written under umask 077 in a subshell, so the
// shell keeps the container's umask.
const terminalMarker = `(umask 077; echo $$ > "$1"); shift; exec "$@"`

// terminalCleanupScript $1=marker hangs up the shell's tree, then
// terminates and kills what is left.
const terminalCleanupScript = `
i=0
while [ ! -s "$1" ] && [ "$i" -lt 20 ]; do sleep 0.1; i=$((i+1)); done
pid=$(cat "$1" 2>/dev/null) || exit 0
case "$pid" in (*[!0-9]*|''|0) exit 1;; esac
children_of() {
  parent="$1"
  for status in /proc/[0-9]*/status; do
    child=""; ppid=""
    while IFS=':' read -r key value; do
      case "$key" in
        Pid) child=${value##*[!0-9]} ;;
        PPid) ppid=${value##*[!0-9]} ;;
      esac
    done < "$status"
    [ "$ppid" = "$parent" ] && printf '%s\n' "$child"
  done
}
signal_tree() {
  signal="$1"; parent="$2"
  for child in $(children_of "$parent"); do signal_tree "$signal" "$child"; done
  kill -"$signal" "$parent" 2>/dev/null || true
}
signal_tree HUP "$pid"
i=0
while kill -0 "$pid" 2>/dev/null && [ "$i" -lt 10 ]; do sleep 0.1; i=$((i+1)); done
if kill -0 "$pid" 2>/dev/null; then
  signal_tree TERM "$pid"
  sleep 0.2
fi
if kill -0 "$pid" 2>/dev/null; then
  signal_tree KILL "$pid"
fi
rm -f "$1"
`

// attachTerminal starts a PTY session: t.Argv, or with none the
// container's interactive shell as a login shell (bash, zsh, then sh,
// zsh first when $SHELL is zsh).
func (p *Provider) attachTerminal(ctx context.Context, cid string, t execenv.TermSpec) (execenv.Terminal, error) {
	workDir, shell, err := p.probe(ctx, cid)
	if err != nil {
		return nil, err
	}
	argv := t.Argv
	if len(argv) == 0 {
		if shell == "" {
			return nil, execenv.ErrNoShell
		}
		argv = []string{shell, "-l"}
	}
	marker := recBase + "/term-" + kernel.RandomHex(16) + ".pid"
	ex, err := p.cli.ExecCreate(ctx, cid, client.ExecCreateOptions{
		Cmd:          append([]string{"/bin/sh", "-c", `PATH=` + systemPath + ` mkdir -p "${1%/*}" 2>/dev/null; ` + terminalMarker, "mochy-terminal", marker}, argv...),
		WorkingDir:   workDir,
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		TTY:          true,
		ConsoleSize:  client.ConsoleSize{Height: uint(t.Rows), Width: uint(t.Cols)},
		Env:          mergeEnv([]string{"TERM=xterm-256color", "COLORTERM=truecolor"}, t.Env),
	})
	if err != nil {
		return nil, classify(err)
	}
	cleanup := func() error {
		ctx, cancel := context.WithTimeout(context.Background(), terminalCleanupTimeout)
		defer cancel()
		return p.terminateTerminal(ctx, cid, marker)
	}
	att, err := attachTerminalExec(ctx, ex.ID, p.cli.ExecAttach, cleanup)
	if err != nil {
		return nil, fmt.Errorf("docker: terminal attach: %w", classify(err))
	}
	return &terminal{p: p, cid: cid, execID: ex.ID, marker: marker, att: att}, nil
}

type terminalExecAttachFunc func(context.Context, string, client.ExecAttachOptions) (client.ExecAttachResult, error)

// attachTerminalExec attaches (and so starts) the exec; a failed attach
// stops what it may have started, as the old runner's did.
func attachTerminalExec(ctx context.Context, execID string, attach terminalExecAttachFunc, cleanup func() error) (client.HijackedResponse, error) {
	resp, err := attach(ctx, execID, client.ExecAttachOptions{TTY: true})
	if err == nil {
		return resp.HijackedResponse, nil
	}
	if cerr := cleanup(); cerr != nil {
		return client.HijackedResponse{}, errors.Join(err, cerr)
	}
	return client.HijackedResponse{}, err
}

func (p *Provider) terminateTerminal(ctx context.Context, cid, marker string) error {
	if _, err := p.sh(ctx, cid, terminalCleanupScript, nil, marker); err != nil && !gone(err) {
		return fmt.Errorf("docker: terminate terminal: %w", err)
	}
	return nil
}

// terminal is one attached PTY; Close ends the shell, not only the attach.
type terminal struct {
	p      *Provider
	cid    string
	execID string
	marker string
	att    client.HijackedResponse

	mu       sync.Mutex
	closed   bool
	closeErr error
}

var (
	_ execenv.Terminal       = (*terminal)(nil)
	_ execenv.TerminalWaiter = (*terminal)(nil)
)

func (t *terminal) Waiter() execenv.TerminalWaiter { return t }

// Read ends with io.EOF once the session ends, also when Close ended it.
func (t *terminal) Read(b []byte) (int, error) {
	n, err := t.att.Reader.Read(b)
	if err != nil {
		t.mu.Lock()
		closed := t.closed
		t.mu.Unlock()
		if closed || errors.Is(err, io.EOF) {
			return n, io.EOF
		}
	}
	return n, err
}

func (t *terminal) Write(b []byte) (int, error) { return t.att.Conn.Write(b) }

func (t *terminal) Resize(ctx context.Context, rows, cols uint16) error {
	_, err := t.p.cli.ExecResize(ctx, t.execID, client.ExecResizeOptions{Height: uint(rows), Width: uint(cols)})
	return classify(err)
}

// Wait is the shell's exit code once the session ended.
func (t *terminal) Wait(ctx context.Context) (int, error) {
	return waitExec(ctx, t.p.cli, t.execID, nil)
}

func (t *terminal) Close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return t.closeErr
	}
	t.closed = true
	ctx, cancel := context.WithTimeout(context.Background(), terminalCleanupTimeout)
	defer cancel()
	t.closeErr = t.cleanup(ctx)
	t.att.Close()
	return t.closeErr
}

func (t *terminal) cleanup(ctx context.Context) error {
	inspect, err := t.p.cli.ExecInspect(ctx, t.execID, client.ExecInspectOptions{})
	if err == nil && execEnded(inspect) {
		_, err := t.p.helper(ctx, t.cid, []string{"rm", "-f", t.marker}, nil)
		if gone(err) {
			return nil
		}
		return err
	}
	if gone(err) {
		return nil
	}
	return t.p.terminateTerminal(ctx, t.cid, t.marker)
}
