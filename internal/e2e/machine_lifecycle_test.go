//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// lifeSession drives a real agent session on the user's computer through
// many rounds, one message per round.
type lifeSession struct {
	t      *testing.T
	s      *proc
	up     *fakeoai.Server
	pc     *computer
	preset string
	branch string
	turns  int
}

// run sends text, lets the model answer with call, and requires the run's
// final text to be end.
func (l *lifeSession) run(call fakeoai.ToolCall, end string) []event {
	l.t.Helper()
	l.up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{call}}, fakeoai.Text(end))
	adm := l.s.send(l.branch, l.preset, call.ID)
	if adm.Queued {
		l.t.Fatalf("turn %d queued behind another run", l.turns+1)
	}
	es := l.s.follow(adm, "").toEndBy(l.t, time.Now().Add(bootTimeout))
	if got := es[len(es)-1]; got.Type != "RUN_FINISHED" || text(es) != end {
		l.t.Fatalf("turn %d ended with %s, text %q", l.turns+1, got.Raw, text(es))
	}
	l.turns++
	return es
}

// computerLifecycle is the setup: a server with the computer paired by
// code, an agent with the file and shell tools, and a tree that mounts it.
func computerLifecycle(t *testing.T) *lifeSession {
	t.Helper()
	if !supported() {
		t.Skip("the mochy client runs commands on darwin and linux only")
	}
	s := startServer(t, "server", pgEngine.dsn(t), filepath.Join(t.TempDir(), "state"), machinesConfig(t, 120)...)
	pc := pairComputer(t, s)
	pc.start()
	eventually(t, "the computer online", func() bool { return s.online(pc.id) })
	up := fakeoai.New(t)
	preset := s.configure(up, "fs", "shell")

	// The first turn mounts the computer, the owner's only one: no card.
	up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "mount", Name: "Environment", Arguments: useOnce(pc.id)}}},
		fakeoai.Text("mounted"))
	adm := s.newTree(preset, "mount")
	st := s.follow(adm, "")
	es := st.toEndBy(t, time.Now().Add(bootTimeout))
	if got := es[len(es)-1]; got.Type != "RUN_FINISHED" || text(es) != "mounted" {
		t.Fatalf("the mount turn ended with %s, text %q", got.Raw, text(es))
	}
	return &lifeSession{t: t, s: s, up: up, pc: pc, preset: preset, branch: adm.Branch, turns: 1}
}

// A paired computer is mounted by code, serves a ten-turn mixed agent
// session (commands, Read/Edit/Write chains, Grep, a background command
// polled by write_stdin and stopped by TaskStop), is renamed mid-session,
// and is then revoked while a background command runs: its connection
// closes revoked, the command ends, the mount is dropped, and the next tool
// call runs in no environment instead of on the revoked machine.
func TestComputerLifecycleLongSession(t *testing.T) {
	t.Parallel()
	l := computerLifecycle(t)
	dir := l.pc.workDir

	l.run(fakeoai.ToolCall{ID: "exec1", Name: "exec_command", Arguments: jsonArgs(map[string]any{
		"cmd": "printf 'alpha\\n' > note.txt", "shell": "/bin/sh", "yield_time_ms": 30000})}, "wrote note")
	l.run(fakeoai.ToolCall{ID: "read1", Name: "Read", Arguments: jsonArgs(map[string]any{
		"file_path": l.pc.path("note.txt")})}, "read note")
	l.run(fakeoai.ToolCall{ID: "edit1", Name: "Edit", Arguments: jsonArgs(map[string]any{
		"file_path": l.pc.path("note.txt"), "old_string": "alpha", "new_string": "beta"})}, "edited note")
	l.run(fakeoai.ToolCall{ID: "write1", Name: "Write", Arguments: jsonArgs(map[string]any{
		"file_path": filepath.Join(dir, "other.txt"), "content": "gamma"})}, "wrote other")
	l.run(fakeoai.ToolCall{ID: "grep1", Name: "Grep", Arguments: jsonArgs(map[string]any{
		"pattern": "beta", "path": dir})}, "searched")

	// A background command: the receipt names a session the next turn
	// polls and then one more stops.
	l.run(fakeoai.ToolCall{ID: "bg", Name: "exec_command", Arguments: jsonArgs(map[string]any{
		"cmd": "echo $$ > bg.pid; while :; do sleep 1; done", "shell": "/bin/sh", "yield_time_ms": 250})}, "started bg")
	task := l.s.tasks(l.branch)["bg"]
	if task.ID == "" || task.Status != "running" {
		t.Fatalf("background task = %+v, want running", task)
	}
	testkit.Eventually(t, "the background command running", testkit.Patience, func() bool { return l.pc.alive("bg.pid") })
	l.run(fakeoai.ToolCall{ID: "poll", Name: "write_stdin", Arguments: jsonArgs(map[string]any{
		"session_id": task.ID, "yield_time_ms": 250})}, "polled")
	l.run(fakeoai.ToolCall{ID: "stop", Name: "TaskStop", Arguments: jsonArgs(map[string]any{
		"task_id": task.ID})}, "stopped")
	testkit.Eventually(t, "the task stopped", testkit.Patience, func() bool { return l.s.tasks(l.branch)["bg"].Status != "running" })
	testkit.Eventually(t, "the command gone", testkit.Patience, func() bool { return !l.pc.alive("bg.pid") })

	// The user renames the computer mid-session.
	l.s.call(http.MethodPatch, "/api/machines/"+l.pc.id, map[string]any{"name": "renamed"}, http.StatusOK, nil)
	var list struct {
		Machines []struct {
			ID, Name string
		} `json:"machines"`
	}
	l.s.call(http.MethodGet, "/api/machines", nil, http.StatusOK, &list)
	if len(list.Machines) != 1 || list.Machines[0].Name != "renamed" {
		t.Fatalf("machines after the rename = %+v", list.Machines)
	}
	l.run(fakeoai.ToolCall{ID: "exec2", Name: "exec_command", Arguments: jsonArgs(map[string]any{
		"cmd": "echo final > final.txt", "shell": "/bin/sh", "yield_time_ms": 30000})}, "ran final")

	// A background command is running when the computer is revoked.
	l.run(fakeoai.ToolCall{ID: "bg2", Name: "exec_command", Arguments: jsonArgs(map[string]any{
		"cmd": "echo $$ > bg2.pid; while :; do sleep 1; done", "shell": "/bin/sh", "yield_time_ms": 250})}, "started bg2")
	testkit.Eventually(t, "the second background command running", testkit.Patience, func() bool { return l.pc.alive("bg2.pid") })
	// The command's end will wake the branch with a run of its own; its
	// answer is scripted before the revocation.
	l.up.Enqueue(fakeoai.Text("noted"))
	asked := len(l.up.ChatRequests())
	l.s.call(http.MethodDelete, "/api/machines/"+l.pc.id, nil, http.StatusNoContent, nil)

	// The client stops on the revoked close, and its commands with it.
	select {
	case <-l.pc.done:
	case <-time.After(30 * time.Second):
		t.Fatal("the client outlived the revocation")
	}
	testkit.Eventually(t, "the revoked task ended", bootTimeout, func() bool { return l.s.tasks(l.branch)["bg2"].Status != "running" })
	testkit.Eventually(t, "the revoked command gone", testkit.Patience, func() bool { return !l.pc.alive("bg2.pid") })
	// The ended command's wake run asks the model, then the branch is idle:
	// the next message is not queued behind it.
	eventually(t, "the command's wake run", func() bool { return len(l.up.ChatRequests()) > asked })
	eventually(t, "the branch idle after the revocation", func() bool {
		b, ok := l.s.activity()[l.branch]
		return ok && !b.Running && b.ActiveRun == nil
	})

	// The next tool call finds no environment: the revoked mount is
	// dropped, and nothing runs on the computer.
	l.run(fakeoai.ToolCall{ID: "after", Name: "exec_command", Arguments: jsonArgs(map[string]any{
		"cmd": "echo ran > ran.txt", "shell": "/bin/sh", "yield_time_ms": 30000})}, "after revoke")
	if _, err := os.ReadFile(l.pc.path("ran.txt")); err == nil {
		t.Fatal("the call after the revocation ran on the computer")
	}
	var env struct {
		Focus  map[string]any   `json:"focus"`
		Mounts []map[string]any `json:"mounts"`
	}
	l.s.call(http.MethodGet, "/api/branches/"+l.branch+"/environment", nil, http.StatusOK, &env)
	if len(env.Mounts) != 0 || env.Focus["machine_id"] != nil {
		t.Fatalf("after the revocation the branch still mounts %+v, focus %+v", env.Mounts, env.Focus)
	}
	res := lastToolResult(l.t, l.s, l.branch)
	if !res.error {
		t.Fatalf("the call after the revocation succeeded: %q", res.text)
	}
	if !strings.Contains(res.text, "environment") && !strings.Contains(res.text, "revoked") && !strings.Contains(res.text, "no focus") {
		t.Fatalf("the call after the revocation said %q", res.text)
	}
}

// toolResult is one tool_result part of a branch's history.
type toolResult struct {
	text  string
	error bool
}

// lastToolResult is the last tool result in branch's history.
func lastToolResult(t *testing.T, s *proc, branch string) toolResult {
	t.Helper()
	var out toolResult
	for _, e := range s.history(branch) {
		var n struct {
			Body struct {
				Parts []struct {
					T      string `json:"t"`
					Text   string `json:"text"`
					Status string `json:"status"`
				} `json:"parts"`
			} `json:"body"`
		}
		if err := json.Unmarshal(e.Raw, &n); err != nil {
			t.Fatal(err)
		}
		for _, p := range n.Body.Parts {
			if p.T == "tool_result" {
				out = toolResult{text: p.Text, error: p.Status == "error"}
			}
		}
	}
	return out
}
