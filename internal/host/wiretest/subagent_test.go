package wiretest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// The sub-agent tests run the Agent tool through the native run API on the
// assembled server: the fake upstream answers the parent, the sub-agent and
// the parent again in the order the runs ask.

// agentChat is a native agent-mode admission body with the agent tool group.
func agentChat(key, text string) map[string]any {
	return map[string]any{
		"key":     key,
		"message": map[string]any{"content": text},
		"agent": map[string]any{
			"inline": map[string]any{
				"instructions": "parent instructions",
				"tools":        []string{"agent"},
				"skills":       []string{},
			},
		},
	}
}

// agentCall is a reply calling Agent with args, as call id.
func agentCall(id string, args map[string]any) fakeoai.Reply {
	b, _ := json.Marshal(args) // plain values
	return fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: id, Name: "Agent", Arguments: string(b)}}}
}

// subagentProc is a started server whose model is up.
func subagentProc(t *testing.T, db store.DB, up *fakeoai.Server) *wireProc {
	t.Helper()
	p := newWireProcWith(t, db, wire.Options{Deploy: upDeploy(up)})
	p.start()
	return p
}

// upRequests are up's chat requests, decoded.
func upRequests(t *testing.T, up *fakeoai.Server) []upCall {
	t.Helper()
	var out []upCall
	for _, r := range up.Requests() {
		if !strings.HasSuffix(r.Path, "/chat/completions") {
			continue
		}
		var c upCall
		if err := json.Unmarshal(r.Body, &c); err != nil {
			t.Fatal(err)
		}
		out = append(out, c)
	}
	return out
}

func (c upCall) has(s string) bool {
	for _, m := range c.Messages {
		if strings.Contains(fmt.Sprint(m.Content), s) {
			return true
		}
	}
	return false
}

// toolResult is the content of the last tool message of c.
func (c upCall) toolResult() string {
	for i := len(c.Messages) - 1; i >= 0; i-- {
		if c.Messages[i].Role == "tool" {
			return fmt.Sprint(c.Messages[i].Content)
		}
	}
	return ""
}

var sessionLine = regexp.MustCompile(`session_id: (\S+)`)

// subagentOrigin is the native OriginJSON of a listed entry.
type subagentOrigin struct {
	Kind         string `json:"kind"`
	ParentTree   string `json:"parent_tree_id"`
	ParentBranch string `json:"parent_branch_id"`
	RootTree     string `json:"root_tree_id"`
	Depth        int    `json:"depth"`
	ToolCall     string `json:"spawned_by_tool_call_id"`
	Task         string `json:"task"`
}

// listed is the branch's entry in the native activity snapshot: its tree,
// title and origin, or false.
func (p *wireProc) listed(branch string) (tree, title string, o *subagentOrigin, ok bool) {
	p.t.Helper()
	var a struct {
		Trees map[string]struct {
			Branches []struct {
				Branch string          `json:"branch_id"`
				Title  string          `json:"title"`
				Origin *subagentOrigin `json:"origin"`
			} `json:"branches"`
		} `json:"trees"`
	}
	p.call(http.MethodGet, activityPath, nil, http.StatusOK, &a)
	for tr, t := range a.Trees {
		for _, b := range t.Branches {
			if b.Branch == branch {
				return tr, b.Title, b.Origin, true
			}
		}
	}
	return "", "", nil, false
}

// toolResultMeta is the subagent status the parent's stream showed for
// call.
func toolResultMeta(fs []frame, call string) string {
	for _, f := range fs {
		if f.typ() != "CUSTOM" || f.ev["name"] != "tool_result_metadata" {
			continue
		}
		v, _ := f.ev["value"].(map[string]any)
		if v["tool_call_id"] != call {
			continue
		}
		if s, ok := v["subagent"].(map[string]any); ok {
			st, _ := s["status"].(string)
			return st
		}
	}
	return ""
}

// By default a sub-agent is a new conversation of its own that sees only its
// prompt and a hidden note naming the parent's conversation, runs with the
// parent's configuration, records who started it (titled by its task), and its
// final message comes back as the call's result, which the parent's model
// reads once; the card learns how it ended.
func TestSubagentFreshContext(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, agentCall("call_1", map[string]any{"description": "Explore auth", "prompt": "find the auth code"}),
			fakeoai.Text("child answer"), fakeoai.Text("parent done"))
		p := subagentProc(t, db, up)
		r := p.send("", agentChat("run-1", "secret parent question"))
		rs := upRequests(t, up)
		if len(rs) != 3 {
			t.Fatalf("upstream calls %d, want parent, child, parent", len(rs))
		}
		child := rs[1]
		if child.has("secret parent question") || !child.has("find the auth code") || !child.has("<subagent-context>") ||
			!child.has("Parent conversation: "+r.tree) || !child.has("parent instructions") {
			t.Fatalf("child request %+v", child.Messages)
		}
		result := rs[2].toolResult()
		sid := sessionLine.FindStringSubmatch(result)
		if sid == nil || !strings.Contains(result, "status: completed") || !strings.Contains(result, "<result>\nchild answer\n</result>") ||
			!strings.Contains(result, "environment_id: none") {
			t.Fatalf("parent read %q", result)
		}
		tree, title, o, ok := p.listed(sid[1])
		want := subagentOrigin{Kind: "delegation", ParentTree: r.tree, ParentBranch: r.branch, RootTree: r.tree, Depth: 1,
			ToolCall: "call_1", Task: "Explore auth"}
		if !ok || tree == r.tree || title != "Explore auth" || o == nil || *o != want ||
			!strings.Contains(result, "conversation_id: "+tree) {
			t.Fatalf("child listed in %q title %q origin %+v (want %+v)", tree, title, o, want)
		}
		if st := toolResultMeta(r.frames, "call_1"); st != "completed" {
			t.Fatalf("card status %q", st)
		}
		// The note is history, hidden from the transcript.
		h := p.history(sid[1])
		for _, m := range h.Messages {
			if strings.Contains(fmt.Sprint(m), "<subagent-context>") {
				t.Fatalf("hidden note shown: %+v", m)
			}
		}
	})
}

// fork=true continues the parent's conversation on a new branch of its tree,
// from the point before the delegating turn: the sub-agent sees the earlier
// turns and the question, nothing of the turn that delegates, and is told
// the request above is its own task.
func TestSubagentForkContinuesOnANewBranch(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t, fakeoai.Text("earlier answer"),
			agentCall("call_1", map[string]any{"description": "Verify plan", "prompt": "check the plan", "fork": true}),
			fakeoai.Text("forked answer"), fakeoai.Text("parent done"))
		p := subagentProc(t, db, up)
		first := p.send("", agentChat("run-1", "earlier question"))
		p.send(first.branch, agentChat("run-2", "current question"))
		rs := upRequests(t, up)
		if len(rs) != 4 {
			t.Fatalf("upstream calls %d", len(rs))
		}
		child := rs[2]
		for _, want := range []string{"earlier question", "earlier answer", "current question", "check the plan", "do it yourself"} {
			if !child.has(want) {
				t.Fatalf("fork misses %q: %+v", want, child.Messages)
			}
		}
		for _, m := range child.Messages {
			if m.Role == "tool" {
				t.Fatalf("fork received the delegating turn: %+v", child.Messages)
			}
		}
		result := rs[3].toolResult()
		sid := sessionLine.FindStringSubmatch(result)
		if sid == nil || !strings.Contains(result, "forked answer") {
			t.Fatalf("parent read %q", result)
		}
		tree, title, o, ok := p.listed(sid[1])
		if !ok || tree != first.tree || sid[1] == first.branch || o == nil || o.ToolCall != "call_1" || o.Depth != 1 ||
			o.ParentBranch != first.branch || title != "Verify plan" {
			t.Fatalf("fork listed in %q title %q origin %+v", tree, title, o)
		}
	})
}

// run_in_background returns the started receipt at once and the parent's
// turn goes on; the sub-agent's report reaches the parent as a task
// notification: at the parent's next boundary when the sub-agent ends
// first, else in the wake run it starts.
func TestSubagentInBackgroundWakesTheParent(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		// The parent's next call and the sub-agent's race for the replies;
		// they are told apart by what they were sent.
		up := fakeoai.New(t, agentCall("call_1", map[string]any{"description": "Slow task", "prompt": "take your time",
			"run_in_background": true}), fakeoai.Text("turn a"), fakeoai.Text("turn b"), fakeoai.Text("noted"))
		p := subagentProc(t, db, up)
		p.send("", agentChat("run-1", "q"))
		testkit.EventuallyNoError(t, "the notice to reach the parent", testkit.Patience, func() error {
			var receipt, notice bool
			for _, c := range upRequests(t, up)[1:] {
				if c.has("<subagent-context>") {
					continue
				}
				receipt = receipt || c.has("Task started in background with ID: ")
				notice = notice || receipt && c.has("task_notification") && c.has("status: completed") &&
					(c.has("&lt;result&gt;\nturn a\n&lt;/result&gt;") || c.has("&lt;result&gt;\nturn b\n&lt;/result&gt;"))
			}
			if !notice {
				return fmt.Errorf("receipt %t, no notice: %d calls", receipt, len(upRequests(t, up)))
			}
			return nil
		})
	})
}
