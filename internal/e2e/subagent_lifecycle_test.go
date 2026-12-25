//go:build e2e

package e2e

import (
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A real command outlives the child's first run. Completing it wakes the same
// child session, whose new result reaches the original parent exactly once.
func TestSubagentCommandWakeReportsToParent(t *testing.T) {
	t.Parallel()
	for _, eng := range []engine{sqliteEngine, pgEngine} {
		for _, background := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/background=%t", eng.name, background), func(t *testing.T) {
				s := startServer(t, "server", eng.dsn(t), filepath.Join(t.TempDir(), "state"), machinesConfig(t, 120)...)
				pc := pairComputer(t, s)
				pc.start()
				eventually(t, "computer online", func() bool { return s.online(pc.id) })
				parent, child := fakeoai.New(t), fakeoai.New(t)
				childPreset := s.configureAgentFor(child, "child", "shell")
				parentPreset := s.configureAgentFor(parent, "parent", "agent")
				mount, wakeHold := fakeoai.NewGate(), fakeoai.NewGate()
				child.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "use", Name: "Environment", Arguments: useOnce(pc.id)}}, Hold: mount},
					fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "cmd", Name: "exec_command", Arguments: jsonArgs(map[string]any{
						"cmd": "while [ ! -e release ]; do sleep 0.05; done; echo command-finished", "shell": "/bin/sh", "yield_time_ms": 250,
					})}}}, fakeoai.Text("interim-child-result"), held(wakeHold, "final-child-result"))
				parent.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "child", Name: "Agent", Arguments: jsonArgs(map[string]any{
					"description": "Command", "prompt": "Run the command", "agent_id": childPreset, "run_in_background": background,
				})}}}, fakeoai.Text("received-first-result"), fakeoai.Text("received-next-result"), fakeoai.Text("received-final-result"))
				adm := s.newTree(parentPreset, "delegate")
				reached(t, mount)
				feed := s.activityEvents()
				snap := feed.until(t, "child session", testkit.Patience, func(u activityUpdate) bool { return branchByToolCall(u, adm.Branch, "child") != "" })
				branch := branchByToolCall(snap, adm.Branch, "child")

				mount.Release()
				eventually(t, "initial result delivered", func() bool {
					requests := parent.ChatRequests()
					return len(requests) >= 2 && strings.Contains(string(requests[len(requests)-1].Body), "interim-child-result") && s.activity()[adm.Branch].idleWith("succeeded")
				})
				before := len(parent.ChatRequests())
				if before != 2 && before != 3 {
					t.Fatalf("parent requests before wake = %d, want 2 or 3", before)
				}
				first := string(parent.ChatRequests()[before-1].Body)
				if strings.Count(first, "interim-child-result") != 1 || !strings.Contains(first, "background_work_pending: true") {
					t.Fatalf("first report: %s", first)
				}
				if s.tasks(branch)["cmd"].Status != "running" {
					t.Fatal("child ending killed its background command")
				}
				if err := os.WriteFile(pc.path("release"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
				reached(t, wakeHold)
				if len(parent.ChatRequests()) != before {
					t.Fatal("wake start notified parent")
				}
				var tasks struct {
					Tasks []struct {
						ID, Tool, Status string
						Session          string `json:"session_id"`
						Call             string `json:"call_id"`
					} `json:"tasks"`
				}
				s.call(http.MethodGet, "/api/trees/"+adm.Tree+"/tasks", nil, http.StatusOK, &tasks)
				current := ""
				for _, task := range tasks.Tasks {
					if task.Session == branch && task.Status == "running" && task.Tool == "Agent" && task.Call == "" {
						current = task.ID
					}
				}
				if current == "" {
					t.Fatalf("continuation missing from parent tasks: %+v", tasks)
				}
				wakeHold.Release()
				eventually(t, "final report delivered", func() bool {
					return len(parent.ChatRequests()) == before+1 && s.activity()[adm.Branch].idleWith("succeeded")
				})
				final := string(parent.ChatRequests()[before].Body)
				if strings.Count(final, "final-child-result") != 1 || !strings.Contains(final, "session_id: "+branch) || !strings.Contains(final, "run_id: "+current) {
					t.Fatalf("final report: %s", final)
				}
				if len(child.ChatRequests()) != 4 {
					t.Fatalf("child requests %d", len(child.ChatRequests()))
				}
				h := s.checkReply(branch, "final-child-result", "completed")
				if got := h[len(h)-1].Body.Origin.Run; got != current {
					t.Fatalf("child reply from %s, want continuation %s", got, current)
				}
				want := "received-next-result"
				if before == 3 {
					want = "received-final-result"
				}
				s.checkReply(adm.Branch, want, "completed")
			})
		}
	}
}
