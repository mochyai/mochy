//go:build e2e

package e2e

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A drain while the instance holds a parked question, a background tool
// on the user's computer and a foreground child hands all three to the
// next instance: the answer on it resumes the question, the child's end
// resumes its parent, and the command's end reports once. Every hop is a
// commit's wake-up, not a poll: each is observed well inside the old two
// second poll.
func TestDrainMidSessionHandsOver(t *testing.T) {
	if !supported() {
		t.Skip("the mochy client runs commands on darwin and linux only")
	}
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	flags := append(machinesConfig(t, 120), "--lease-ttl", "2s", "--drain-grace", "3s", "--drain-probe-delay", "0s",
		"--ask-away-timeout", "10m")
	upQ := fakeoai.New(t, fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_ask", Name: "AskUserQuestion", Arguments: askArgs}}},
		fakeoai.Text("noted"))
	upC := fakeoai.New(t)
	childHold, childRetry := fakeoai.NewGate(), fakeoai.NewGate()
	upChild := fakeoai.New(t, held(childHold, "child answer"), held(childRetry, "child answer"))
	upT := fakeoai.New(t)

	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), flags...)
	pc := pairComputer(t, a)
	pc.start()
	eventually(t, "the computer online", func() bool { return a.online(pc.id) })
	presetQ := a.configureAgentFor(upQ, "e2e-q", "interaction")
	presetChild := a.configureAgentFor(upChild, "e2e-child")
	presetC := a.configureAgentFor(upC, "e2e-c", "agent")
	presetT := a.configureAgentFor(upT, "e2e-t", "shell")

	// A run parked on a question.
	admQ := a.newTree(presetQ, "ask me")
	stQ := a.follow(admQ, "")
	stQ.until(t, func(e event) bool { return e.Type == "CUSTOM" && e.Name == "ask_user_question" })

	// A parent parked on a foreground child, the child's round in flight.
	delegateCall := fakeoai.NewGate()
	upC.Enqueue(fakeoai.Reply{Hold: delegateCall, ToolCalls: []fakeoai.ToolCall{{ID: "call_child", Name: "Agent",
		Arguments: jsonArgs(map[string]any{"description": "Child", "prompt": "child work", "agent_id": presetChild})}}},
		fakeoai.Text("child done"))
	admC := a.newTree(presetC, "delegate")
	a.follow(admC, "")
	reached(t, delegateCall)
	delegated := time.Now()
	delegateCall.Release()
	testkit.Eventually(t, "the delegated child's round", 2*time.Second, func() bool {
		return len(upChild.ChatRequests()) >= 1
	})
	if took := time.Since(delegated); took >= 2*time.Second {
		t.Fatalf("the delegation started its child %v after the call", took)
	}
	reached(t, childHold)

	// A background command on the user's computer.
	mount := fakeoai.NewGate()
	upT.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_use", Name: "Environment",
		Arguments: useOnce(pc.id)}}, Hold: mount},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_sh", Name: "exec_command",
			Arguments: jsonArgs(map[string]any{"cmd": `while [ ! -e go ]; do sleep 0.05; done; echo bg-done`,
				"shell": "/bin/sh", "yield_time_ms": 500})}}},
		fakeoai.Text("started"), fakeoai.Text("saw the command output"))
	admT := a.newTree(presetT, "run a command")
	stT := a.follow(admT, "")
	reached(t, mount)
	mount.Release()
	if es := stT.toEnd(t); text(es) != "started" {
		t.Fatalf("the command's turn = %q after %s", text(es), types(es))
	}
	testkit.Eventually(t, "the command in the background", testkit.Patience, func() bool {
		return a.tasks(admT.Branch)["call_sh"].Status == "running"
	})

	// B is up; A drains with the child's round still in flight and exits
	// past its grace, leaving the attempt to the lease.
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)
	pc.proxy.online(b.addr())
	a.signal(syscall.SIGTERM)
	requireDeadlineExit(t, a, bootTimeout)
	eventually(t, "the computer on B", func() bool { return b.holds(pc.id) })

	// The foreground child's round is retried on B; its end wakes the
	// parent there, without a poll.
	reached(t, childRetry)
	childEnded := time.Now()
	childRetry.Release()
	testkit.Eventually(t, "the parent's round after the child's end", 2*time.Second, func() bool {
		return len(upC.ChatRequests()) >= 2
	})
	if took := time.Since(childEnded); took >= 2*time.Second {
		t.Fatalf("the child's conclusion reached the parent %v after it was served", took)
	}
	if es := b.follow(admC, "").toEnd(t); text(es) != "child done" {
		t.Fatalf("the parent's run = %q", text(es))
	}

	// The answer lands on B; the parked run resumes there at once.
	q := waitPendingQuestion(t, b, admQ.Branch)
	answered := time.Now()
	b.call(http.MethodPost, "/api/questions/"+q.ID+"/answer",
		answerOf("MySQL", "Billing"), http.StatusOK, nil)
	testkit.Eventually(t, "the answered run's round", 2*time.Second, func() bool {
		return len(upQ.ChatRequests()) >= 2
	})
	if took := time.Since(answered); took >= 2*time.Second {
		t.Fatalf("the answer resumed the run %v after it was posted", took)
	}
	if es := b.follow(admQ, "").toEnd(t); text(es) != "noted" {
		t.Fatalf("the answered run = %q", text(es))
	}

	// The command ends; its notice reaches the branch on B once.
	baseT := len(upT.ChatRequests())
	if baseT != 3 {
		t.Fatalf("the command's branch asked %d times before its end, want 3", baseT)
	}
	if err := os.WriteFile(pc.path("go"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	commandEnded := time.Now()
	testkit.Eventually(t, "the run the command's notice starts", 2*time.Second, func() bool {
		return len(upT.ChatRequests()) >= baseT+1
	})
	if took := time.Since(commandEnded); took >= 2*time.Second {
		t.Fatalf("the command's end reached the branch %v after it finished", took)
	}
	wake := upT.ChatRequests()[baseT]
	if n := strings.Count(string(wake.Body), "task_notification"); n != 1 {
		t.Fatalf("the wake run read %d notices, want once: %s", n, wake.Body)
	}
	if n := strings.Count(string(wake.Body), `Output:\nbg-done`); n != 1 {
		t.Fatalf("the wake run read the command's output %d times, want once: %s", n, wake.Body)
	}
	testkit.Eventually(t, "the branch idle after the notice", testkit.Patience, func() bool {
		l := b.activity()[admT.Branch]
		return !l.Running && l.LatestRun != nil && l.LatestRun.Status == "succeeded"
	})
	if n := len(upT.ChatRequests()); n != baseT+1 {
		t.Fatalf("the command's end woke the branch %d times, want once", n-baseT)
	}
}
