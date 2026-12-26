//go:build darwin || linux

package app_test

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

// Keep the command tools’ public descriptions, schemas and saved-output notice in sync with the baseline.
func TestCopyMatchesBaseline(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile("testdata/exec_copy_golden.json")
	if err != nil {
		t.Fatal(err)
	}
	var want map[string]string
	if err := json.Unmarshal(b, &want); err != nil {
		t.Fatal(err)
	}
	e := frozenEnv(t)
	got := map[string]string{}
	for _, name := range []string{app.ToolExecCommand, app.ToolWriteStdin, domain.ToolTaskStop} {
		info := toolInfo(t, e, name)
		got[name+".desc"] = info.Desc
		s, err := info.ParamsOneOf.ToJSONSchema()
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := json.Marshal(s)
		got[name+".params"] = string(raw)
	}
	long := strings.Repeat("abcdefgh\n", 400)
	got["poll.truncated.saved"], _ = domain.FormatPollWithDisplay("", "sess", "", domain.Poll{Output: long, Wall: time.Second, Exited: true}, 50, "/x", domain.SavedNote("/x"), false, false)
	for k, w := range want {
		g := got[k]
		if strings.HasSuffix(k, ".params") {
			// Property order is the schema builder's; the content must match.
			var gm, wm map[string]any
			_ = json.Unmarshal([]byte(g), &gm)
			_ = json.Unmarshal([]byte(w), &wm)
			if !reflect.DeepEqual(gm, wm) {
				t.Errorf("%s =\n%s\nwant\n%s", k, g, w)
			}
			continue
		}
		if g != w {
			t.Errorf("%s =\n%q\nwant\n%q", k, g, w)
		}
	}
}

// Ports of 910e189 TestExecSessionInteract, TestInteractWritesCharsVerbatim,
// TestInteractReturnsOnlyOutputSinceLastRead and biz
// TestWriteStdinToolForwardsInput: write_stdin types on the session's
// terminal and returns only what followed the last read; the exit is
// returned once.
func TestExecSessionInteract(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, o := e.backgroundAt(t, "name? ", `printf 'name? '; read -r name; echo "hello $name"; read -r again; echo "bye $again"`, "tty", true)
	if !strings.Contains(text(o), "Process running with session ID "+string(inv.Exec)+"\nOutput:\nname? ") {
		t.Fatalf("exec_command = %q", text(o))
	}
	first := e.stdin(t, inv.Exec, "bob\n", "yield_time_ms", 1000)
	if out := wall(text(first)); !strings.HasPrefix(out, "Wall time: 0.0000 seconds\nProcess running with session ID "+string(inv.Exec)+"\n") ||
		!strings.Contains(out, "hello bob") || strings.Contains(out, "name?") {
		t.Fatalf("first write = %q; want only the new output", out)
	}
	if first.IsError || first.Read == nil || first.Read.Session != inv.Exec || first.Read.Exit {
		t.Fatalf("first write read %+v", first.Read)
	}
	second := e.stdin(t, inv.Exec, "ann\n", "yield_time_ms", 3000)
	if out := text(second); !strings.Contains(out, "Process exited with code 0\n") || !strings.Contains(out, "bye ann") ||
		strings.Contains(out, "hello bob") || !second.Read.Exit {
		t.Fatalf("second write = %q (read %+v)", out, second.Read)
	}
	if st := e.s.read(inv.Exec); !st.Exit || st.Offset != second.Read.Offset || st.Reader != "" {
		t.Fatalf("committed read %+v", st)
	}
}

// Ports of 910e189 TestExecSessionAfterCompletionIsNoLongerRunning,
// TestExecSessionAfterStopIsNoLongerRunning and the S09 answers of
// TestWriteStdinLookupErrors, word for word.
func TestWriteStdinLookupErrors(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	live, _ := e.background(t, "npm run dev -- --port 3000; sleep 30", "yield_time_ms", 250)
	defer stopNow(t, e.env, live, toolrt.Outcome{Deferred: deferredOf(t, e, live)})
	done, _ := e.background(t, "sleep 30", "yield_time_ms", 250)
	e.s.end(done.Exec, execdomain.Completed)
	stopped, _ := e.background(t, "sleep 30", "yield_time_ms", 250)
	e.s.end(stopped.Exec, execdomain.Cancelled)
	fetch := e.inv("WebFetch", `{}`)
	e.s.mu.Lock()
	e.s.tasks[fetch.Exec] = &task{view: execapp.TaskView{ID: fetch.Exec, Tool: "WebFetch", Status: execapp.TaskRunning}}
	e.s.mu.Unlock()

	e.s.mu.Lock()
	e.s.tasks[live.Exec].view.StartedAt = time.Now().Add(-3 * time.Second)
	e.s.mu.Unlock()
	running := "\nRunning exec_command sessions:\n- " + string(live.Exec) + " (running 3s): npm run dev -- --port 3000; sleep 30"
	for _, tc := range []struct{ name, id, want string }{
		{"unknown", "nope", errText("Unknown session ID nope" + running)},
		{"empty", "", errText("Unknown session ID " + running)},
		{"not an id", "a b", errText("Unknown session ID a b" + running)},
		{"finished", string(done.Exec), errText("Session " + string(done.Exec) + " is no longer running (status: completed)" + running)},
		{"stopped", string(stopped.Exec), errText("Session " + string(stopped.Exec) + " is no longer running (status: cancelled)" + running)},
		{"not a session", string(fetch.Exec), errText("this background task is not an exec_command session and does not take input. " +
			"Wait for its completion notification, or use TaskStop to stop it")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantExact(t, e.stdin(t, kernel.ExecID(tc.id), ""), true, tc.want)
		})
	}
	e.s.end(live.Exec, execdomain.Completed)
	wantExact(t, e.stdin(t, "nope", ""), true, errText("Unknown session ID nope\nNo exec_command sessions are running in this conversation."))
}

func deferredOf(t *testing.T, e shellEnv, inv toolrt.Invocation) *tool.Deferred {
	t.Helper()
	e.s.mu.Lock()
	defer e.s.mu.Unlock()
	return &tool.Deferred{Kind: tool.DeferBackground, Exec: inv.Exec, Pos: inv.Pos, Handle: e.s.tasks[inv.Exec].handle}
}

// Port of 910e189 TestWriteStdinReportsStorageFailure: a lookup that
// fails for storage says so, never "Unknown session ID".
func TestWriteStdinReportsStorageFailure(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	e.s.fail = errDown
	got := text(e.stdin(t, "s1", ""))
	if got != errText("look up process s1: database down") {
		t.Fatalf("result %q", got)
	}
}

// Ports of 910e189 TestExecSessionExplainsClosedStdin,
// TestPipeRejectsOtherInput, TestPipeCtrlCInterruptsInsteadOfWriting and
// TestWriteStdinCtrlCWithoutTerminal: a session without a terminal takes
// no input but Ctrl-C, which interrupts its group (exit 130).
func TestWriteStdinWithoutTerminal(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, _ := e.background(t, "echo ready; while :; do :; done", "yield_time_ms", 300)
	wantExact(t, e.stdin(t, inv.Exec, "y\n"), true,
		errText("stdin is closed for this session; rerun exec_command with tty=true to keep stdin open"))
	o := e.stdin(t, inv.Exec, "\x03", "yield_time_ms", 3000)
	if !strings.Contains(text(o), "Process exited with code 130\n") || strings.Contains(text(o), "ready") {
		t.Fatalf("Ctrl-C = %q", text(o))
	}
}

// Port of 910e189 TestTerminalCtrlCIsInput: on a terminal Ctrl-C is a
// byte the terminal turns into SIGINT itself.
func TestTerminalCtrlCIsInput(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, _ := e.backgroundAt(t, "armed", `trap 'echo caught; exit 4' INT; echo armed; while :; do sleep 0.05; done`, "tty", true)
	if o := e.stdin(t, inv.Exec, "\x03", "yield_time_ms", 3000); !strings.Contains(text(o), "caught") || !strings.Contains(text(o), "exited with code 4") {
		t.Fatalf("Ctrl-C on a terminal = %q", text(o))
	}
}

// Ports of 910e189 TestSendNowInterruptsWriteStdinWait and
// TestWriteStdinInterruptEndsWait: a send-now ends a poll's wait early,
// the session keeps running and the result says so.
func TestSendNowEndsWriteStdinWait(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, o := e.background(t, "echo a; sleep 30", "yield_time_ms", 250)
	defer stopNow(t, e.env, inv, o)
	call := e.inv(app.ToolWriteStdin, `{"session_id":"`+string(inv.Exec)+`","yield_time_ms":60000}`)
	now := make(chan struct{})
	call.YieldNow = now
	time.AfterFunc(200*time.Millisecond, func() { close(now) })
	start := time.Now()
	got := e.exec(t, call)
	if time.Since(start) > 3*time.Second || !strings.Contains(text(got), "Process running with session ID "+string(inv.Exec)) {
		t.Fatalf("poll = %q after %v; want it back at the send-now", text(got), time.Since(start))
	}
}

// A drain ends a poll's wait as a send-now does: the session keeps running,
// the result says so, and what the poll read is not read again.
func TestDrainEndsWriteStdinWait(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, o := e.background(t, "echo mark-1; sleep 0.4; echo mark-2; sleep 30", "yield_time_ms", 250)
	defer stopNow(t, e.env, inv, o)
	call := e.inv(app.ToolWriteStdin, `{"session_id":"`+string(inv.Exec)+`","yield_time_ms":60000}`)
	drain := make(chan struct{})
	call.Drain = drain
	time.AfterFunc(800*time.Millisecond, func() { close(drain) })
	start := time.Now()
	got := e.exec(t, call)
	e.s.commit(call.Exec, got)
	if time.Since(start) > 3*time.Second || !strings.Contains(text(got), "Process running with session ID "+string(inv.Exec)) {
		t.Fatalf("poll = %q after %v; want it back at the drain", text(got), time.Since(start))
	}
	next := e.stdin(t, inv.Exec, "", "yield_time_ms", 5000)
	if n := strings.Count(text(got)+text(next), "mark-2"); n != 1 {
		t.Fatalf("mark-2 read %d times across the drained poll %q and the next %q", n, text(got), text(next))
	}
}

// Port of 910e189 TestSuspendDuringStdinPollKeepsCommandRunning: a poll
// whose run drains detaches; the command runs on and a later read sees it.
func TestSuspendDuringStdinPollKeepsCommandRunning(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, _ := e.background(t, "sleep 0.6; echo late", "yield_time_ms", 250)
	call := e.inv(app.ToolWriteStdin, `{"session_id":"`+string(inv.Exec)+`","yield_time_ms":20000}`)
	ctx, cancel := context.WithCancel(testCtx(t))
	time.AfterFunc(100*time.Millisecond, cancel)
	if _, err := e.cat.Execute(ctx, call); err == nil {
		t.Fatal("a drained poll returned a result")
	}
	if o := e.stdin(t, inv.Exec, "", "yield_time_ms", 5000); !strings.Contains(text(o), "late") || !strings.Contains(text(o), "exited with code 0") {
		t.Fatalf("after the drain = %q", text(o))
	}
}

// Port of 910e189 TestInteractReturnsEarlyOnExit: a poll returns once the
// command exits, not at the end of its wait.
func TestWriteStdinReturnsOnExit(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, _ := e.background(t, "sleep 0.5; echo fin", "yield_time_ms", 250)
	start := time.Now()
	o := e.stdin(t, inv.Exec, "", "yield_time_ms", 60000)
	if time.Since(start) > 5*time.Second || !strings.Contains(text(o), "exited with code 0\nOutput:\nfin\n") {
		t.Fatalf("poll = %q after %v", text(o), time.Since(start))
	}
}

// Port of 910e189 TestInteractWaitsForYield: a poll of a quiet command
// waits its (bounded) yield and answers it running.
func TestWriteStdinWaitsForYield(t *testing.T) {
	t.Parallel()
	e := newShellEnv(t, app.Deps{Clock: newFastClock(20)})
	inv, o := e.background(t, "sleep 30", "yield_time_ms", 250)
	defer stopNow(t, e.env, inv, o)
	start := time.Now()
	got := e.stdin(t, inv.Exec, "", "yield_time_ms", 1000)
	if d := time.Since(start); d < 200*time.Millisecond || !strings.Contains(text(got), "Process running with session ID") {
		t.Fatalf("poll = %q after %v; want the 5s minimum on the clock", text(got), d)
	}
}

// Port of 910e189 TestInteractInterruptEndsWaitEarly via a prompt: a poll
// of a terminal session that goes quiet on a prompt returns early.
func TestWriteStdinReturnsAtPrompt(t *testing.T) {
	t.Parallel()
	e := newShellEnv(t, app.Deps{Clock: newFastClock(50)})
	inv, o := e.background(t, `sleep 0.2; printf 'Proceed? [y/N] '; sleep 30`, "tty", true, "yield_time_ms", 250)
	defer stopNow(t, e.env, inv, o)
	start := time.Now()
	got := e.stdin(t, inv.Exec, "", "yield_time_ms", 300000)
	if time.Since(start) > 3*time.Second || !strings.Contains(text(got), "Proceed? [y/N] ") {
		t.Fatalf("poll = %q after %v", text(got), time.Since(start))
	}
}

// Ports of 910e189 TestExecSessionStop and biz TestTaskStopToolContract:
// TaskStop of a running session kills it and answers the exit layout with
// the output nobody read; another task answers its task view.
func TestExecSessionStop(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, receipt := e.backgroundAt(t, "seen\n", "echo seen; "+gated("go")+"; echo unread; sleep 30")
	e.s.stop = func(ctx context.Context, id kernel.ExecID) (string, error) {
		got := stopNow(t, e.env, inv, toolrt.Outcome{Deferred: deferredOf(t, e, inv)})
		return text(got), nil
	}
	writeWorldFile(t, e.env, "go", "go")
	e.waitOutput(t, inv, receipt, "unread\n")
	o := e.exec(t, e.inv(domain.ToolTaskStop, `{"task_id":"`+string(inv.Exec)+`"}`))
	if out := text(o); o.IsError || !strings.Contains(out, "Process exited with code 143\nOutput:\nunread\n") || strings.Contains(out, "seen") {
		t.Fatalf("TaskStop = %q", out)
	}
	again := e.exec(t, e.inv(domain.ToolTaskStop, `{"task_id":"`+string(inv.Exec)+`"}`))
	var v execapp.TaskView
	if json.Unmarshal([]byte(text(again)), &v) != nil || v.Status != "cancelled" {
		t.Fatalf("repeated TaskStop = %q, want the task view", text(again))
	}
	fetch := e.inv("WebFetch", `{}`)
	e.s.mu.Lock()
	e.s.tasks[fetch.Exec] = &task{view: execapp.TaskView{ID: fetch.Exec, Tool: "WebFetch", Status: execapp.TaskRunning}}
	e.s.mu.Unlock()
	e.s.stop = func(context.Context, kernel.ExecID) (string, error) { return "fetched", nil }
	if got := text(e.exec(t, e.inv(domain.ToolTaskStop, `{"task_id":"`+string(fetch.Exec)+`"}`))); !strings.HasPrefix(got, `{"id":"`+string(fetch.Exec)) {
		t.Fatalf("TaskStop of another task = %q, want its task view alone", got)
	}
	for _, id := range []string{"absent", "a b", ""} {
		wantExact(t, e.exec(t, e.inv(domain.ToolTaskStop, `{"task_id":"`+id+`"}`)), true, errText("background task not found"))
	}
}

// Port of 910e189 TestExecSessionStopUnconfirmed: a session the stop could
// not see end says so.
func TestExecSessionStopUnconfirmed(t *testing.T) {
	t.Parallel()
	e := frozenEnv(t)
	inv, o := e.background(t, "sleep 30", "yield_time_ms", 250)
	defer stopNow(t, e.env, inv, o)
	wantExact(t, e.exec(t, e.inv(domain.ToolTaskStop, `{"task_id":"`+string(inv.Exec)+`"}`)), true,
		errText("could not confirm the process stopped"))
}

// An empty write_stdin poll on a just-ended exec_command session of the same
// branch returns its pending TaskNotice output (respecting max_output_tokens)
// and marks that notice for withdrawal in the round commit (with the ended
// error as fallback if the notice was already claimed, and leaving Read nil).
// Non-empty writes (including Ctrl-C), cross-branch polls, and sessions whose
// notice is absent still report the session no longer running.
func TestWriteStdinEndedSessionPendingNotice(t *testing.T) {
	t.Parallel()
	setup := func(t *testing.T, noticeText string) (shellEnv, toolrt.Invocation, inboxdomain.Item) {
		t.Helper()
		e := newShellEnv(t, app.Deps{})
		done, _ := e.background(t, "echo start; sleep 30", "yield_time_ms", 250)
		t.Cleanup(func() { stopNow(t, e.env, done, toolrt.Outcome{Deferred: deferredOf(t, e, done)}) })
		e.s.end(done.Exec, execdomain.Completed)

		var notice inboxdomain.Item
		if noticeText != "" {
			key := app.CompletionNoticeKey(done.Exec)
			var err error
			notice, _, err = inboxdomain.NewItem(
				inboxdomain.ItemIDFor(done.Owner, key), done.Branch, done.Owner,
				inboxdomain.TaskNotice, inboxdomain.NextCall,
				inboxdomain.Content{Text: noticeText, Notice: app.TaskNotice(done.Exec, execdomain.Completed)},
				key, time.Now(),
			)
			if err != nil {
				t.Fatal(err)
			}
			e.n.add(notice)
		}
		return e, done, notice
	}

	const defaultNotice = "Wall time: 1.2500 seconds\nProcess exited with code 0\nOutput:\nfinished\n"

	t.Run("non-empty write still errors while notice is pending", func(t *testing.T) {
		e, done, _ := setup(t, defaultNotice)
		wantErr := errText("Session " + string(done.Exec) + " is no longer running (status: completed)\nNo exec_command sessions are running in this conversation.")
		for _, chars := range []string{"y\n", "\x03"} {
			got := e.stdin(t, done.Exec, chars)
			wantExact(t, got, true, wantErr)
			if got.Read != nil || got.WithdrawNotice != nil {
				t.Errorf("chars=%q returned Read=%+v WithdrawNotice=%+v, want zero", chars, got.Read, got.WithdrawNotice)
			}
		}
	})

	t.Run("cross-branch empty poll does not steal another branch's notice", func(t *testing.T) {
		e, done, _ := setup(t, defaultNotice)
		inv := e.inv(app.ToolWriteStdin, `{"session_id":"`+string(done.Exec)+`"}`)
		inv.Branch = "other-branch"
		got := e.exec(t, inv)
		wantErr := errText("Session " + string(done.Exec) + " is no longer running (status: completed)\nNo exec_command sessions are running in this conversation.")
		wantExact(t, got, true, wantErr)
		if got.Read != nil || got.WithdrawNotice != nil {
			t.Fatalf("cross-branch Read=%+v WithdrawNotice=%+v, want zero", got.Read, got.WithdrawNotice)
		}
	})

	t.Run("empty poll returns pending notice and marks withdrawal with fallback", func(t *testing.T) {
		e, done, notice := setup(t, defaultNotice)
		got := e.stdin(t, done.Exec, "")
		wantExact(t, got, false, defaultNotice)
		if got.Read != nil {
			t.Fatalf("Read = %+v, want nil", got.Read)
		}
		wantFallback := errText("Session " + string(done.Exec) + " is no longer running (status: completed)\nNo exec_command sessions are running in this conversation.")
		if got.WithdrawNotice == nil || got.WithdrawNotice.Item != string(notice.ID()) || got.WithdrawNotice.Fallback != wantFallback {
			t.Fatalf("WithdrawNotice = %+v, want item=%q fallback=%q", got.WithdrawNotice, notice.ID(), wantFallback)
		}
	})

	t.Run("max_output_tokens preserves header lines and truncates body", func(t *testing.T) {
		header := "Wall time: 2.0000 seconds\nProcess exited with code 0\n" +
			domain.SavedNote("/tmp/tool-results/s-0.txt") + "\nOutput:\n"
		body := strings.Repeat("abcdefgh\n", 200)
		e, done, notice := setup(t, header+body)

		got := e.stdin(t, done.Exec, "", "max_output_tokens", 20)
		wantBody, truncated := domain.TruncateMiddle(body, domain.OutputBudget(20))
		if !truncated {
			t.Fatal("expected body to truncate")
		}
		wantExact(t, got, false, header+wantBody)
		if !strings.HasPrefix(text(got), header) {
			t.Fatalf("truncated ended notice lost header:\n%s", text(got))
		}
		if got.WithdrawNotice == nil || got.WithdrawNotice.Item != string(notice.ID()) {
			t.Fatalf("WithdrawNotice = %+v, want item %q", got.WithdrawNotice, notice.ID())
		}
	})

	t.Run("notice storage failure surfaces instead of hiding as missing", func(t *testing.T) {
		e, done, _ := setup(t, defaultNotice)
		e.n.fail = errDown
		got := e.stdin(t, done.Exec, "")
		wantExact(t, got, true, errText("look up notice for "+string(done.Exec)+": database down"))
	})

	t.Run("empty poll when notice is absent returns ended error", func(t *testing.T) {
		e, done, _ := setup(t, "")
		wantErr := errText("Session " + string(done.Exec) + " is no longer running (status: completed)\nNo exec_command sessions are running in this conversation.")
		got := e.stdin(t, done.Exec, "")
		wantExact(t, got, true, wantErr)
		if got.Read != nil || got.WithdrawNotice != nil {
			t.Fatalf("Read=%+v WithdrawNotice=%+v, want zero", got.Read, got.WithdrawNotice)
		}
	})
}
