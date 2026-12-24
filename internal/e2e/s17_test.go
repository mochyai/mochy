//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// branchByToolCall is the branch of a sub-agent a parent's call started.
func branchByToolCall(u activityUpdate, parent, call string) string {
	for _, tree := range u.Activities {
		for _, b := range tree.Branches {
			if b.Origin != nil && b.Origin.ParentSessionID == parent && b.Origin.ToolCallID == call {
				return b.Session
			}
		}
	}
	return ""
}

// S17 across instances: the parent on A delegates three children and A is
// killed while all three run. B takes over: the children retry, the one held
// past the takeover is released, and the parent reads all three conclusions.
// Stopping the parent then ends the foreground child only; the background
// child finishes and its report still reaches the branch.
func TestS17DelegateAcrossInstances(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	flags := []string{"--lease-ttl", "2s"}
	parentUp, childUp := fakeoai.New(t), fakeoai.New(t)
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"), flags...)
	childPreset := a.configureAgentFor(childUp, "e2e-s17-child")
	preset := a.configureAgentFor(parentUp, "e2e-s17-parent", "agent")

	calls := make([]fakeoai.ToolCall, 3)
	for i := range calls {
		calls[i] = fakeoai.ToolCall{ID: fmt.Sprintf("call_%d", i+1), Name: "Agent",
			Arguments: jsonArgs(map[string]any{"description": fmt.Sprintf("task %d", i+1),
				"prompt": fmt.Sprintf("do task %d", i+1), "agent_id": childPreset})}
	}
	parentUp.Enqueue(fakeoai.Reply{ToolCalls: calls}, fakeoai.Text("parent read three"))
	gates := []*fakeoai.Gate{fakeoai.NewGate(), fakeoai.NewGate(), fakeoai.NewGate(), fakeoai.NewGate()}
	childUp.Enqueue(held(gates[0], "report one"), held(gates[1], "report two"), held(gates[2], "report three"),
		fakeoai.Text("retry one"), fakeoai.Text("retry two"), held(gates[3], "retry three"))

	adm := a.newTree(preset, "delegate three")
	for i := range 3 {
		reached(t, gates[i])
	}
	a.kill()

	b := startServer(t, "B", dsn, filepath.Join(dir, "b"), flags...)
	// B takes the three children over and retries their rounds; the third
	// retry is held until after the takeover.
	testkit.Eventually(t, "the children retried on B", testkit.Patience, func() bool {
		return len(childUp.ChatRequests()) >= 6
	})
	gates[3].Release()
	testkit.Eventually(t, "the parent's round after its conclusions", 30*time.Second, func() bool {
		return len(parentUp.ChatRequests()) >= 2
	})
	reqs := parentUp.ChatRequests()
	second := reqs[1]
	results := toolResults(t, second.Body)
	if len(results) != 3 {
		t.Fatalf("the parent read %d conclusions, want 3: %v", len(results), results)
	}
	for _, want := range []string{"retry one", "retry two", "retry three"} {
		if n := strings.Count(string(second.Body), want); n != 1 {
			t.Fatalf("the parent read %q %d times, want once", want, n)
		}
	}
	testkit.Eventually(t, "the parent idle after the conclusions", testkit.Patience, func() bool {
		l := b.activity()[adm.Branch]
		return !l.Running && l.LatestRun != nil && l.LatestRun.Status == "succeeded"
	})
	if n := len(parentUp.ChatRequests()); n != 2 {
		t.Fatalf("the parent asked %d times, want the delegating round and the conclusions", n)
	}

	// Stopping a parent parked beside a foreground and a background child
	// ends the foreground child only; the background one reports later.
	baseParent, baseChild := len(parentUp.ChatRequests()), len(childUp.ChatRequests())
	fg, bg := fakeoai.NewGate(), fakeoai.NewGate()
	childUp.Enqueue(held(fg, "fg report"), held(bg, "bg report"))
	parentUp.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
		{ID: "call_5", Name: "Agent", Arguments: jsonArgs(map[string]any{"description": "fg work", "prompt": "fg work", "agent_id": childPreset})},
		{ID: "call_6", Name: "Agent", Arguments: jsonArgs(map[string]any{"description": "bg work", "prompt": "bg work", "agent_id": childPreset, "run_in_background": true})},
	}}, fakeoai.Text("parent saw the background notice"), fakeoai.Text("parent read the report"))

	body := message(preset, "stop while holding")
	body["key"] = key()
	var stopped admission
	b.call(http.MethodPost, "/api/trees", body, http.StatusAccepted, &stopped)
	st := b.follow(stopped, "")
	st.until(t, func(e event) bool {
		return e.Type == "TOOL_CALL_RESULT" && strings.Contains(e.Raw, `"call_6"`)
	})
	testkit.Eventually(t, "both children running", testkit.Patience, func() bool {
		return len(childUp.ChatRequests()) >= baseChild+2
	})
	feed := b.activityEvents()
	snap := feed.until(t, "the list", testkit.Patience, func(u activityUpdate) bool { return u.Snapshot })
	fgBranch, bgBranch := branchByToolCall(snap, stopped.Branch, "call_5"), branchByToolCall(snap, stopped.Branch, "call_6")
	if fgBranch == "" || bgBranch == "" {
		t.Fatalf("children of the stop are not listed: %+v", snap)
	}

	b.call(http.MethodPost, "/api/v1/sessions/"+stopped.Branch+"/cancel", nil, http.StatusOK, nil)
	es := st.toEndBy(t, time.Now().Add(testkit.Patience))
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" && (end.Type != "RUN_ERROR" || end.Code != "cancelled") {
		t.Fatalf("the stopped parent ended with %s", end.Raw)
	}
	testkit.Eventually(t, "the foreground child cancelled", testkit.Patience, func() bool {
		l := b.activity()[fgBranch]
		return !l.Running && l.LatestRun != nil && l.LatestRun.Status == "cancelled"
	})
	if l := b.activity()[bgBranch]; !l.Running {
		t.Fatalf("the stop ended the background child: %+v", l)
	}

	fg.Release()
	bg.Release()
	testkit.Eventually(t, "the background child's notice", testkit.Patience, func() bool {
		return len(parentUp.ChatRequests()) >= baseParent+2
	})
	last := parentUp.ChatRequests()[baseParent+1]
	if n := strings.Count(string(last.Body), "task_notification"); n != 1 {
		t.Fatalf("the wake run read %d notices, want once: %s", n, last.Body)
	}
	if n := len(childUp.ChatRequests()); n != baseChild+2 {
		t.Fatalf("the children started %d rounds after the stop, want one each", n-baseChild)
	}
}
