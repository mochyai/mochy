package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	einotool "github.com/cloudwego/eino/components/tool"
	"github.com/cloudwego/eino/schema"

	envapp "github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// ToolWriteStdin is the name of the tool that writes to a session.
const ToolWriteStdin = domain.ToolWriteStdin

// outcomeTool is a tool whose run gives the whole Outcome, a read of a
// command it carries included.
type outcomeTool struct {
	info   *schema.ToolInfo
	traits tool.Traits
	run    func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error)
}

func (t outcomeTool) Info(context.Context) (*schema.ToolInfo, error) { return t.info, nil }
func (t outcomeTool) Traits() tool.Traits                            { return t.traits }
func (t outcomeTool) Run(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
	return t.run(ctx, sc, args)
}

var _ toolrt.OutcomeRunner = outcomeTool{}

// InvokableRun exists only to satisfy eino's tool interface; Execute runs
// the tool through run.
func (t outcomeTool) InvokableRun(context.Context, string, ...einotool.Option) (string, error) {
	return "", errors.New("tools: this tool runs only through the agent loop")
}

func execScope(sc toolrt.Scope) execapp.ToolScope {
	return execapp.ToolScope{Owner: sc.Owner, RunExec: sc.RunExec}
}

// The old lookup answers (910e189 service/background_stdin.go:18-140).
var (
	errNotSession = errors.New("this background task is not an exec_command session and does not take input. " +
		"Wait for its completion notification, or use TaskStop to stop it")
	errStdinClosed = errors.New("stdin is closed for this session; rerun exec_command with tty=true to keep stdin open")
)

type stdinArgs struct {
	SessionID       string `json:"session_id"`
	Chars           string `json:"chars,omitempty"`
	YieldTimeMs     int    `json:"yield_time_ms,omitempty"`
	MaxOutputTokens int    `json:"max_output_tokens,omitempty"`
}

// writeStdin writes to an exec_command session of the conversation and
// returns its output since the model last read it. The read commits with
// the call's result (Outcome.Read); until then the session's end waits
// for it. A rerun would type the input again, so it is not Idempotent.
// Like TaskStop it is in every run's set, with or without the shell group
// (old biz/task_stop.go configureBackgroundTools).
func writeStdin(s Sessions, worlds Worlds, resolve *envapp.ResolveWorld, notices Notices, clock kernel.Clock) toolrt.Tool {
	st := stdin{s: s, worlds: worlds, resolve: resolve, notices: notices, clock: clock}
	return outcomeTool{
		info: info(ToolWriteStdin, "Writes characters to an existing exec_command session and returns recent output. "+
			"Prefer automatic completion notifications over routine polling; use write_stdin only when you need intermediate output or must answer a prompt.",
			map[string]*schema.ParameterInfo{
				"session_id": str("Session ID returned by exec_command for a process that is still running."),
				"chars":      str("Bytes to write to stdin. Defaults to empty, which polls without writing."),
				"yield_time_ms": integer("Wait before yielding output. Non-empty writes default to 250 ms and cap at 30000 ms; " +
					"empty polls wait 5000-300000 ms by default. Timing has some overhead: to wait for the session to finish, " +
					"set it a little longer than you expect it to keep running."),
				"max_output_tokens": integer(descMaxOutputTokens),
			}, "session_id"),
		traits: tool.Traits{Idempotent: tool.No, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: GroupShell, NoSpill: true, EveryRun: true},
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a stdinArgs
			if err := decode(args, &a); err != nil {
				return errorOutcome(err), nil
			}
			out, err := st.interact(ctx, sc, a)
			if err != nil {
				return settle(ctx, err)
			}
			return out, nil
		},
	}
}

// errAwaiting ends a write_stdin wait that saw the session go quiet on a
// prompt.
var errAwaiting = errors.New("tools: session awaits input")

// stdin is what write_stdin reaches sessions through.
type stdin struct {
	s       Sessions
	worlds  Worlds
	resolve *envapp.ResolveWorld
	notices Notices
	clock   kernel.Clock
}

func (x stdin) interact(ctx context.Context, sc toolrt.Scope, a stdinArgs) (toolrt.Outcome, error) {
	id := strings.TrimSpace(a.SessionID)
	sess, err := x.lookup(ctx, sc, id)
	if err != nil {
		return toolrt.Outcome{}, err
	}
	if sess.Ended {
		//lint:ignore ST1005 model-facing text, the old words
		endedErr := fmt.Errorf("Session %s is no longer running (status: %s)%s", id, sess.View.Status, x.running(ctx, sc))
		if a.Chars == "" {
			text, notice, ok, err := x.endedNotice(ctx, sc, sess, a.MaxOutputTokens)
			if err != nil {
				return toolrt.Outcome{}, fmt.Errorf("look up notice for %s: %w", id, err)
			}
			if ok {
				o := toolrt.Outcome{
					Result: textResult(text),
					WithdrawNotice: &toolrt.NoticeWithdraw{
						Item:     notice,
						Fallback: toolrt.ErrorText(endedErr),
					},
				}
				if disp, ok := domain.ParseCommandNoticeDisplay("poll", id, text); ok {
					o.Display = withDisplay(nil, domain.ToolDisplayKey, disp)
				}
				return o, nil
			}
		}
		return toolrt.Outcome{}, endedErr
	}
	h, err := domain.DecodeHandle(sess.Handle)
	if err != nil {
		return toolrt.Outcome{}, err
	}
	var ea execArgs
	_ = decode(h.Args, &ea) // exec_command's Start already parsed them
	ref := execenv.Ref{Provider: h.Provider, Handle: h.RefHandle}
	var w execenv.World
	if x.resolve != nil && sc.Branch != "" {
		w, err = x.resolve.OpenTarget(ctx, sc.Branch, envapp.CallTarget{
			Ref:      ref,
			Machine:  kernel.MachineID(h.Machine),
			WorldKey: execenv.WorldKey(h.WorldKey),
			WorldID:  h.WorldID,
		})
	} else if x.resolve != nil {
		w, err = x.resolve.OpenForOwner(ctx, sc.Owner, ref)
	} else {
		w, err = x.worlds.Open(ctx, ref)
	}
	if err != nil {
		return toolrt.Outcome{}, err
	}
	key := execenv.StartKey(h.StartKey)
	if err := send(ctx, w, key, a.Chars); err != nil {
		return toolrt.Outcome{}, err
	}
	start := x.clock.Now()
	wctx, cancel := kernel.ClockTimeout(ctx, x.clock, domain.WriteStdinYield(a.Chars, a.YieldTimeMs))
	defer cancel()
	if sc.YieldNow != nil || sc.Drain != nil {
		// Send-now ends the wait early: this call has nothing to move to
		// the background. So does a drain: the command keeps running, and
		// the next process reads it on from what this read commits.
		go func() {
			select {
			case <-sc.YieldNow:
				cancel()
			case <-sc.Drain:
				cancel()
			case <-wctx.Done():
			}
		}()
	}
	var watch func(*domain.Tail) error
	if ea.TTY {
		watch = func(*domain.Tail) error { return errAwaiting }
	}
	tl := &domain.Tail{From: sess.Read.Offset}
	exit, err := follow(wctx, toolrt.Scope{World: w}, key, tl, x.clock, sess.Read.Offset, watch)
	switch {
	case err == nil, errors.Is(err, errAwaiting), ctx.Err() == nil && wctx.Err() != nil:
	default:
		return toolrt.Outcome{}, err
	}
	out, end := tl.Unread(sess.Read.Offset, exit != nil)
	p := domain.Poll{Output: out, Wall: x.clock.Now().Sub(start), Exited: exit != nil}
	aborted, lost := false, false
	if exit != nil {
		p.ExitCode = domain.ExitCode(exit.Code, exit.Signal)
		aborted, lost = exit.Aborted, exit.Lost
	}
	savedPath, savedLine := saveOutput(ctx, w, id, sess.Read.Offset, out, a.MaxOutputTokens)
	action := "poll"
	if a.Chars != "" {
		action = "write"
	}
	text, disp := domain.FormatPollWithDisplay(action, id, "", p, a.MaxOutputTokens, savedPath, savedLine, aborted, lost)
	return toolrt.Outcome{
		Result:  textResult(text),
		Display: withDisplay(nil, domain.ToolDisplayKey, disp),
		Read:    &tool.ProcessRead{Session: sess.View.ID, Offset: end, Exit: exit != nil},
	}, nil
}

// lookup fetches session id, marking this call as its reader when it is still
// running, or answers why it is not an exec_command session in the old words.
// Ended exec_command sessions are returned with Ended set so interact can
// serve a pending completion notice on an empty poll.
func (x stdin) lookup(ctx context.Context, sc toolrt.Scope, id string) (execapp.Session, error) {
	exec, err := kernel.ParseID[kernel.ExecID](id)
	if err != nil {
		return execapp.Session{}, x.unknown(ctx, sc, id)
	}
	sess, err := x.s.BeginRead(ctx, execScope(sc), exec, sc.Exec)
	switch {
	case errors.Is(err, execapp.ErrTaskNotFound):
		return execapp.Session{}, x.unknown(ctx, sc, id)
	case err != nil:
		return execapp.Session{}, fmt.Errorf("look up process %s: %w", id, err)
	case sess.View.Tool != ToolExecCommand:
		return execapp.Session{}, errNotSession
	}
	return sess, nil
}

// endedNotice returns the pending completion notice for an ended exec_command
// session of the caller's own branch so an empty poll receives its final output
// directly and commits the notice's withdrawal with the tool result. Sessions
// started on another branch keep their notice for that branch.
func (x stdin) endedNotice(ctx context.Context, sc toolrt.Scope, sess execapp.Session, maxOutputTokens int) (string, string, bool, error) {
	if x.notices == nil || sess.View.Session != sc.Branch {
		return "", "", false, nil
	}
	it, ok, err := x.notices.Do(ctx, kernel.Principal{Owner: sc.Owner}, sc.Branch, CompletionNoticeKey(sess.View.ID))
	if err != nil || !ok {
		return "", "", false, err
	}
	return truncateEndedNotice(it.Content().Text, maxOutputTokens), string(it.ID()), true, nil
}

// truncateEndedNotice applies an explicit max_output_tokens budget to a
// completion notice while preserving the header lines up through "Output:\n"
// (including exit status and any saved-output reference).
func truncateEndedNotice(text string, maxTokens int) string {
	if maxTokens <= 0 {
		return text
	}
	const sep = "Output:\n"
	header, body, ok := strings.Cut(text, sep)
	if !ok {
		out, _ := domain.TruncateMiddle(text, domain.OutputBudget(maxTokens))
		return out
	}
	out, _ := domain.TruncateMiddle(body, domain.OutputBudget(maxTokens))
	return header + sep + out
}

func (x stdin) unknown(ctx context.Context, sc toolrt.Scope, id string) error {
	return errors.New("Unknown session ID " + id + x.running(ctx, sc))
}

// running lists the conversation's live sessions so a model that lost
// track of an ID can find it again; a list that cannot be read says so.
func (x stdin) running(ctx context.Context, sc toolrt.Scope) string {
	ss, err := x.s.Running(ctx, execScope(sc), ToolExecCommand)
	if err != nil {
		return "\nRunning exec_command sessions could not be listed: " + err.Error()
	}
	if len(ss) == 0 {
		return "\nNo exec_command sessions are running in this conversation."
	}
	slices.SortStableFunc(ss, func(a, b execapp.Session) int { return a.View.StartedAt.Compare(b.View.StartedAt) })
	var b strings.Builder
	b.WriteString("\nRunning exec_command sessions:")
	for _, r := range ss {
		var cmd string
		if h, err := domain.DecodeHandle(r.Handle); err == nil {
			var ea execArgs
			if decode(h.Args, &ea) == nil {
				cmd = ea.Cmd
			}
		}
		age := max(x.clock.Now().Sub(r.View.StartedAt), 0).Round(time.Second)
		fmt.Fprintf(&b, "\n- %s (running %s): %s", r.View.ID, age, clip(cmd, 80))
	}
	return b.String()
}

func clip(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if utf8.RuneCountInString(text) <= limit {
		return text
	}
	return string([]rune(text)[:limit]) + "…"
}

// send types chars on the session's terminal. Without one only Ctrl-C is
// taken, as SIGINT for the command's group.
func send(ctx context.Context, w execenv.World, key execenv.StartKey, chars string) error {
	if chars == "" {
		return nil
	}
	err := w.Process().Write(ctx, key, []byte(chars))
	switch {
	case errors.Is(err, execenv.ErrStdinClosed) && chars == "\x03":
		if err := w.Process().Interrupt(ctx, key); err != nil {
			return fmt.Errorf("interrupt: %w", err)
		}
		return nil
	case errors.Is(err, execenv.ErrStdinClosed):
		return errStdinClosed
	case err != nil:
		return fmt.Errorf("write stdin: %w", err)
	}
	return nil
}

// taskStop stops a background task of the conversation through
// execution's one stop entry (910e189 biz/task_stop.go, service
// background_stdin.go stopTask). A running exec_command session answers
// as write_stdin does, with its exit and the output not yet read; any
// other task with its task view. An id in a Monitor's form goes to stopper
// instead and never reaches execution.
func taskStop(s Sessions, stopper toolrt.TaskStopper) toolrt.Tool {
	return outcomeTool{
		info: info(domain.ToolTaskStop, "Stops a running exec_command session or background task in this conversation. "+
			"A session's whole process tree is asked to stop and killed if still running after a short grace period "+
			"(on Windows, killed at once), and the result is its final output and exit code. "+
			"For another task the returned status is final only after execution has exited. "+
			"It also stops a Monitor: pass the task_id Monitor returned. Repeating is safe.",
			map[string]*schema.ParameterInfo{"task_id": str("Session ID from exec_command, or background task ID from a receipt")}, "task_id"),
		traits: tool.Traits{Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.No, Group: GroupShell, NoSpill: true, EveryRun: true},
		run: func(ctx context.Context, sc toolrt.Scope, args string) (toolrt.Outcome, error) {
			var a struct {
				TaskID string `json:"task_id"`
			}
			if err := decode(args, &a); err != nil {
				return errorOutcome(err), nil
			}
			raw := strings.TrimSpace(a.TaskID)
			if toolrt.IsMonitorTaskID(raw) {
				return stopElsewhere(ctx, stopper, sc, raw)
			}
			id, err := kernel.ParseID[kernel.ExecID](raw)
			if err != nil {
				return errorOutcome(execapp.ErrTaskNotFound), nil
			}
			out, err := s.StopTask(ctx, execScope(sc), id)
			switch {
			case errors.Is(err, execapp.ErrTaskNotFound):
				// The old words, without the id the service adds.
				return errorOutcome(execapp.ErrTaskNotFound), nil
			case err != nil:
				return settle(ctx, err)
			case out.View.Tool == ToolExecCommand && out.Stopped && out.View.Status == execapp.TaskRunning:
				return errorOutcome(errors.New("could not confirm the process stopped")), nil
			case out.View.Tool == ToolExecCommand && out.Stopped:
				o := textOutcome(out.Result)
				if disp, ok := domain.ParseCommandNoticeDisplay("stop", string(id), out.Result); ok {
					o.Display = withDisplay(nil, domain.ToolDisplayKey, disp)
				}
				return o, nil
			}
			view, err := json.Marshal(out.View)
			if err != nil {
				return toolrt.Outcome{}, err
			}
			return textOutcome(string(view)), nil
		},
	}
}

// stopElsewhere stops id through the context that owns it. Without one, or
// when id names nothing this conversation may stop, the answer is a missing
// background task's, as it was before such ids had an owner.
func stopElsewhere(ctx context.Context, st toolrt.TaskStopper, sc toolrt.Scope, id string) (toolrt.Outcome, error) {
	if st == nil {
		return errorOutcome(execapp.ErrTaskNotFound), nil
	}
	text, err := st.StopTask(ctx, sc, id)
	switch {
	case errors.Is(err, toolrt.ErrTaskNotFound):
		return errorOutcome(execapp.ErrTaskNotFound), nil
	case err != nil:
		return settle(ctx, err)
	}
	return textOutcome(text), nil
}
