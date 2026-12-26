package shelltool

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app/toolbase"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// ToolExecCommand is the name of the shell tool.
const ToolExecCommand = domain.ToolExecCommand

// execArgs mirror Codex's exec_command arguments (910e189
// exec_command.go:39-48).
type execArgs struct {
	Cmd             string `json:"cmd"`
	Workdir         string `json:"workdir,omitempty"`
	Shell           string `json:"shell,omitempty"`
	TTY             bool   `json:"tty,omitempty"`
	YieldTimeMs     int    `json:"yield_time_ms,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
	Description     string `json:"description,omitempty"`
}

const execCommandDescription = `Runs a shell command and returns its output, or a session ID if it is still running when the yield time ends.

Each call starts a fresh shell (the environment's default shell, or the one shell names) in the working directory; shell state such as cd or exported variables does not carry over. Starts or wakes the target environment if needed.

Write cmd in that shell's language; the environment info names the platform and default shell. On Windows the default is PowerShell, or cmd.exe where PowerShell is missing, and paths look like C:/Users/me.

If the active environment has type=user_machine, commands run directly on the user's real computer, not in a sandbox. It cannot be reset: ask the user before installing software, deleting files, or changing system or global configuration.

A command still running after yield_time_ms keeps running in the background under the returned session ID, and you are notified when it exits. A session ID means running, not success. Use write_stdin with that session_id to read new output or send input, and TaskStop to stop it. Commands that read from stdin need tty=true; without it stdin is closed.

Unless there is a specific reason, such as an explicit user request, do not rely on detached jobs (tmux, screen, nohup ... &). Their status changes will not wake you to continue the task because the jobs are untracked. In cloud environments, idle sleep or reclamation can also terminate them. If output lines should wake you while the command runs, start it with a streaming Monitor. Configure startup services only when explicitly requested.

IMPORTANT: Avoid using this tool to run ` + "`find`" + `, ` + "`grep`" + `, ` + "`cat`" + `, ` + "`head`" + `, ` + "`tail`" + `, ` + "`sed`" + `, ` + "`awk`" + `, or ` + "`echo`" + ` commands, unless explicitly instructed or after you have verified that a dedicated tool cannot accomplish your task. Instead, use the appropriate dedicated tool as this will provide a much better experience for the user:

 - Directory layout & file search: Use Tree or Glob (NOT ls or find)
 - Content search: Prefer Grep over shell grep or rg
 - Read files: Use Read (NOT cat/head/tail)
 - Edit files: Use Edit (NOT sed/awk)
 - Write files: Use Write (NOT echo >/cat <<EOF)

# Instructions
 - Before creating new directories or files, verify the parent directory exists and is the intended location (e.g. with Tree).
 - Always quote file paths that contain spaces with double quotes in your command (e.g., cd "path with spaces/file.txt")
 - Prefer workdir or absolute paths over ` + "`cd`" + `.
 - When issuing multiple commands:
  - Multiple exec_command calls in a single message run sequentially in call order (each waits for the previous call to finish or yield).
  - If commands depend on each other and should stop on failure, prefer a single call chained with '&&' (Windows PowerShell 5.1 has no '&&': use ` + "`cmd1; if ($?) { cmd2 }`" + `).
  - Use ';' only when you need to run commands sequentially but don't care if earlier commands fail.
  - For long-running commands that do not need to block later work, pass a smaller yield_time_ms so they yield a background session ID early; wait for their exit notifications before running dependent commands.
 - For git commands:
  - Prefer to create a new commit rather than amending an existing commit.
  - Before running destructive operations (e.g., git reset --hard, git push --force, git checkout --), consider whether there is a safer alternative that achieves the same goal. Only use destructive operations when they are truly the best approach.
  - Never skip hooks (--no-verify) or bypass signing (--no-gpg-sign, -c commit.gpgsign=false) unless the user has explicitly asked for it. If a hook fails, investigate and fix the underlying issue.
 - Avoid unnecessary ` + "`sleep`" + ` commands:
  - Do not sleep between commands that can run immediately — just run them.
  - Do not retry failing commands in a sleep loop — diagnose the root cause.
  - To wait for a long command, let it yield and continue independent work, or end your turn when nothing else can be done; its exit notification resumes the conversation.
`

// The old parameter descriptions (910e189 exec_command.go:41-47).
const (
	descMaxOutputTokens = "Output token budget (default 10000)."
)

// execCommand runs cmd in the World as a process its StartKey, derived
// from the exec, names: dispatching the call again reattaches instead of
// running the command twice, so it is Idempotent. reads says how far the
// model has read the command, which a result that ends it skips.
type execCommand struct {
	reads Reads
	clock kernel.Clock
}

func (execCommand) Info(context.Context) (*schema.ToolInfo, error) {
	return toolbase.Info(ToolExecCommand, execCommandDescription, map[string]*schema.ParameterInfo{
		"cmd":     toolbase.Str("Shell command to execute."),
		"workdir": toolbase.Str("Working directory; relative paths resolve against the environment's working directory, which is also the default."),
		"shell":   toolbase.Str("Shell to run cmd with, a path or a name on PATH such as bash, zsh, pwsh or cmd. Defaults to the environment's default shell."),
		"tty":     toolbase.Boolean("Run on a pseudo-terminal so write_stdin can send input. Defaults to false: stdin is closed, and stdout and stderr are merged."),
		"yield_time_ms": toolbase.Integer("How long to wait for output before yielding. Defaults to 120000 ms; bounded to 250-600000 ms. " +
			"Timing has some overhead: to wait for a command to finish, set it a little longer than you expect the command to take."),
		"max_output_tokens": toolbase.Integer(descMaxOutputTokens),
		"description":       toolbase.Str("Clear, concise description of what this command does in 5-10 words, shown to the user."),
	}, "cmd"), nil
}

// Traits: the result fits the output budget on its own, so it is never
// saved as a whole (NoSpill).
func (execCommand) Traits() tool.Traits {
	return tool.Traits{Idempotent: tool.Yes, Yieldable: tool.Yes, ConcurrentSafe: tool.No, Group: toolbase.GroupShell, Needs: tool.Needs{World: true}, NoSpill: true}
}

// InvokableRun exists only to satisfy eino's tool interface; Execute runs
// exec_command through Start and Await.
func (execCommand) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	return "", errors.New("tools: exec_command runs only through the agent loop")
}

// YieldAfter is how long the call waits before its command goes to the
// background.
func (execCommand) YieldAfter(args string) time.Duration {
	var a execArgs
	_ = toolbase.Decode(args, &a) // Start already refused arguments that do not decode
	return domain.ExecYield(a.YieldTimeMs)
}

// execKey is the command's key in its world: the exec id, the session ID
// and task ID the model and the user see, which the client's log names too
// (old process=<task>). Exec ids are kernel ids, so no other key (grep-,
// grepf-) can be one.
func execKey(exec kernel.ExecID) execenv.StartKey { return execenv.StartKey(exec) }

// Start checks the call and starts its command: workdir resolves against
// the world's root and must be a directory, before anything runs.
func (execCommand) Start(ctx context.Context, sc toolrt.Scope, args string) (execenv.StartKey, error) {
	if sc.World == nil {
		return "", domain.ErrNeedsWorld
	}
	var a execArgs
	if err := toolbase.Decode(args, &a); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.Cmd) == "" {
		return "", errors.New("cmd is required")
	}
	dir, err := workdir(ctx, sc.World, a.Workdir)
	if err != nil {
		return "", err
	}
	key := execKey(sc.Exec)
	return key, sc.World.Process().Start(ctx, key, execenv.Cmd{Script: a.Cmd, Shell: a.Shell, Dir: dir, TTY: a.TTY})
}

// workdir is the world path of dir, empty for the default.
func workdir(ctx context.Context, w execenv.World, dir string) (string, error) {
	if dir == "" {
		return "", nil
	}
	t, err := w.FS().Resolve(ctx, dir)
	if err != nil {
		return "", fmt.Errorf("workdir %s: %w", dir, err)
	}
	info, err := w.FS().Stat(ctx, t)
	if err != nil {
		return "", fmt.Errorf("workdir %s: %w", t.DisplayPath, err)
	}
	if !info.IsDir {
		return "", fmt.Errorf("workdir %s is not a directory", t.DisplayPath)
	}
	return t.Path, nil
}

// Await follows the command's output from offset 0, reporting each chunk
// as output and progress, until it exits or ctx ends. Ended by the yield,
// the result is the running layout with the session ID and the output so
// far, which the call's receipt becomes; on the exit it is the exit layout
// with what the model has not read yet. In a background continuation on a
// terminal, a silence on what looks like a prompt is hinted.
func (x execCommand) Await(ctx context.Context, sc toolrt.Scope, key execenv.StartKey, args string) (toolrt.Outcome, error) {
	var a execArgs
	_ = toolbase.Decode(args, &a) // Start already refused arguments that do not decode
	start := x.clock.Now()
	tl := &domain.Tail{}
	var watch func(tl *domain.Tail) error
	if a.TTY && sc.Hint != nil {
		watch = x.hinter(ctx, sc)
	}
	exit, err := follow(ctx, sc, key, tl, x.clock, -1, watch)
	switch {
	case err == nil:
		return x.exited(ctx, sc, tl, *exit, a)
	case errors.Is(context.Cause(ctx), toolbase.ErrYield):
		return x.running(ctx, sc, tl, x.clock.Now().Sub(start), a.MaxOutputTokens), nil
	}
	return toolrt.Outcome{}, err
}

// running is the result of a call whose command still runs: the output so
// far, which the model has now read.
func (x execCommand) running(ctx context.Context, sc toolrt.Scope, tl *domain.Tail, wall time.Duration, maxTokens int) toolrt.Outcome {
	out, end := tl.Unread(0, false)
	p := domain.Poll{Output: out, Wall: wall}
	savedPath, savedLine := saveOutput(ctx, sc.World, string(sc.Exec), 0, out, maxTokens)
	text, disp := domain.FormatPollWithDisplay("", string(sc.Exec), "You will be notified when this command exits.\n", p, maxTokens, savedPath, savedLine, false, false)
	return toolrt.Outcome{
		Result:  toolbase.TextResult(text),
		Display: toolbase.WithDisplay(nil, domain.ToolDisplayKey, disp),
		Running: true,
		Read:    &tool.ProcessRead{Session: sc.Exec, Offset: end},
	}
}

// exited is the result of a command that exited: what the model has not
// read of its output, once a read in flight committed. A continuation's
// result is its notice, at the default budget.
func (x execCommand) exited(ctx context.Context, sc toolrt.Scope, tl *domain.Tail, e execenv.Exit, a execArgs) (toolrt.Outcome, error) {
	st, err := x.reads.WaitRead(ctx, sc.Exec)
	if err != nil {
		return toolrt.Outcome{}, err
	}
	out, _ := tl.Unread(st.Offset, true)
	maxTokens := a.MaxOutputTokens
	if sc.Lease == nil {
		maxTokens = 0
	}
	code := domain.ExitCode(e.Code, e.Signal)
	p := domain.Poll{Output: out, Wall: max(x.clock.Now().Sub(st.StartedAt), 0), Exited: true, ExitCode: code}
	savedPath, savedLine := saveOutput(ctx, sc.World, string(sc.Exec), st.Offset, out, maxTokens)
	var prefix string
	switch {
	case e.Aborted:
		prefix = "The command was stopped before it started.\n"
	case e.Lost:
		prefix = "The command vanished without an exit status.\n"
	}
	text, disp := domain.FormatPollWithDisplay("", string(sc.Exec), prefix, p, maxTokens, savedPath, savedLine, e.Aborted, e.Lost)
	display := toolbase.WithDisplay(nil, domain.ToolDisplayKey, disp)
	if e.Aborted || e.Lost {
		return toolrt.Outcome{Result: toolbase.TextResult(text), Display: display, IsError: true}, nil
	}
	return toolrt.Outcome{Result: toolbase.TextResult(text), Display: display, Failed: code != 0}, nil
}

// hinter reports the command's possible prompt once per silence; the
// output a read in flight (write_stdin) is taking is left alone, and a
// hint never quotes what the model has read or an earlier hint quoted. A
// hint is only a hint: one whose read state cannot be read is skipped,
// and the command's own wait goes on.
func (x execCommand) hinter(ctx context.Context, sc toolrt.Scope) func(tl *domain.Tail) error {
	var hinted int64
	return func(tl *domain.Tail) error {
		st, busy, err := x.reads.ReadOf(ctx, sc.Exec)
		if err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "skip a background input hint", "exec", sc.Exec, "error", err)
		}
		if err != nil || busy {
			return nil
		}
		out, end := tl.Unread(max(hinted, st.Offset), false)
		hinted = end
		sc.Hint(domain.TailLines(out, domain.HintTailBytes))
		return nil
	}
}

func (execCommand) Stop(ctx context.Context, sc toolrt.Scope, key execenv.StartKey) error {
	return sc.World.Process().Kill(ctx, key, killGrace)
}

// killGrace is how long a stopped command gets between TERM and KILL.
const killGrace = 2 * time.Second

var (
	_ toolrt.Resumable = execCommand{}
)
