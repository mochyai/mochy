package wiretest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/host/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A sub-agent's life beyond the first answer, through the Agent tool and
// the native routes: the id the parent reads back as session_id addresses the
// child's own branch, so a later delegation naming it runs that branch
// again (the child sees its earlier task and answer, and the new task is
// its next message) instead of starting another child; and deleting the
// parent conversation's branch leaves the child, with both of its turns,
// readable and listed.
func TestSubagentSessionLifecycle(t *testing.T) {
	t.Parallel()
	matrix.Run(t, wire.Migrations(), func(t *testing.T, db store.DB) {
		up := fakeoai.New(t,
			agentCall("call_1", map[string]any{"description": "Survey", "prompt": "survey the repo"}),
			fakeoai.Text("first survey"), fakeoai.Text("parent saw the survey"))
		p := subagentProc(t, db, up)
		first := p.send("", agentChat("run-1", "start the survey"))
		rs := upRequests(t, up)
		if len(rs) != 3 {
			t.Fatalf("upstream calls %d, want parent, child, parent", len(rs))
		}
		m := sessionLine.FindStringSubmatch(rs[2].toolResult())
		if m == nil {
			t.Fatalf("parent read %q", rs[2].toolResult())
		}
		child := m[1]

		up.Enqueue(agentCall("call_2", map[string]any{"description": "Survey again", "prompt": "now the tests", "session_id": child}),
			fakeoai.Text("second survey"), fakeoai.Text("parent saw both"))
		second := p.send(first.branch, agentChat("run-2", "continue the survey"))
		rs = upRequests(t, up)
		if second.branch != first.branch {
			t.Fatalf("the second run is on %s, not the parent's branch %s", second.branch, first.branch)
		}
		// Only a request of the child carries its hidden context note.
		var followUps []upCall
		for _, c := range rs[3:] {
			if c.has("<subagent-context>") && c.has("now the tests") {
				followUps = append(followUps, c)
			}
		}
		if len(followUps) != 1 {
			t.Fatalf("%d requests of the child saw the follow-up task, want one", len(followUps))
		}
		if f := followUps[0]; !f.has("survey the repo") || !f.has("first survey") || f.has("start the survey") {
			t.Fatalf("the follow-up child request %+v, want its own history and no parent turn", f.Messages)
		}
		result := rs[len(rs)-1].toolResult()
		if got := sessionLine.FindStringSubmatch(result); got == nil || got[1] != child || !strings.Contains(result, "second survey") {
			t.Fatalf("parent read %q, want the same child session %s", result, child)
		}

		p.call(http.MethodDelete, branchesPath+first.branch, nil, http.StatusNoContent, nil)
		p.call(http.MethodGet, branchesPath+first.branch+"/messages", nil, http.StatusNotFound, nil)
		if _, _, _, ok := p.listed(child); !ok {
			t.Fatal("deleting the parent removed the sub-agent from the list")
		}
		var texts []string
		for _, msg := range p.history(child).Messages {
			if msg.Node.Role == "user" || msg.Node.Role == "assistant" {
				texts = append(texts, msg.Node.text())
			}
		}
		for _, want := range []string{"survey the repo", "first survey", "now the tests", "second survey"} {
			if !strings.Contains(strings.Join(texts, "|"), want) {
				t.Fatalf("child history %q lacks %q", texts, want)
			}
		}
	})
}
