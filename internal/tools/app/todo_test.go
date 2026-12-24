//go:build darwin || linux

package app_test

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/tools/domain"
)

func decodeTodoDisplay(t *testing.T, raw json.RawMessage) domain.TodoDisplay {
	t.Helper()
	var env map[string]domain.TodoDisplay
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("unmarshal display %s: %v", raw, err)
	}
	d, ok := env[domain.TodoDisplayKey]
	if !ok {
		t.Fatalf("display %s missing key %q", raw, domain.TodoDisplayKey)
	}
	return d
}

func TestTodoWrite(t *testing.T) {
	t.Parallel()
	e := generalEnv(t)
	existing := []tool.TodoItem{
		{Content: "Inspect auth handler", Status: tool.TodoInProgress},
		{Content: "Update tests", Status: tool.TodoPending},
		{Content: "Run verify", Status: tool.TodoPending},
	}

	for _, tc := range []struct {
		name     string
		prev     []tool.TodoItem
		args     string
		isError  bool
		wantText string
		wantDisp *domain.TodoDisplay
	}{
		{
			name:     "init full list",
			args:     `{"todos":[{"content":"Implement feature","status":"in_progress"},{"content":"Write tests","status":"pending"}]}`,
			wantText: "Plan shown (2 steps; active: #1 Implement feature).",
			wantDisp: &domain.TodoDisplay{
				Action: domain.TodoActionInit,
				Todos: []domain.TodoItem{
					{Content: "Implement feature", Status: domain.TodoInProgress},
					{Content: "Write tests", Status: domain.TodoPending},
				},
				Active:  &domain.TodoDisplayStep{Step: 1, Content: "Implement feature"},
				Started: &domain.TodoDisplayStep{Step: 1, Content: "Implement feature"},
			},
		},
		{
			name:     "legacy activeForm tolerated",
			args:     `{"todos":[{"content":"Implement feature","activeForm":"Implementing feature","status":"in_progress"}]}`,
			wantText: "Plan shown (1 step; active: #1 Implement feature).",
			wantDisp: &domain.TodoDisplay{
				Action:  domain.TodoActionInit,
				Todos:   []domain.TodoItem{{Content: "Implement feature", Status: domain.TodoInProgress}},
				Active:  &domain.TodoDisplayStep{Step: 1, Content: "Implement feature"},
				Started: &domain.TodoDisplayStep{Step: 1, Content: "Implement feature"},
			},
		},
		{
			name:     "all completed full list keeps todos in display",
			prev:     existing[:2],
			args:     `{"todos":[{"content":"Task A","status":"completed"},{"content":"Task B","status":"completed"}]}`,
			wantText: "All 2 steps completed. Write your closing response to the user now.",
			wantDisp: &domain.TodoDisplay{
				Action: domain.TodoActionComplete,
				Todos: []domain.TodoItem{
					{Content: "Task A", Status: domain.TodoCompleted},
					{Content: "Task B", Status: domain.TodoCompleted},
				},
				Completed: []domain.TodoDisplayStep{
					{Step: 1, Content: "Task A"},
					{Step: 2, Content: "Task B"},
				},
			},
		},
		{
			name:     "clear empty list",
			prev:     existing,
			args:     `{"todos":[]}`,
			wantText: "Plan cleared.",
			wantDisp: &domain.TodoDisplay{
				Action: domain.TodoActionClear,
				Todos:  []domain.TodoItem{},
			},
		},
		{
			name:     "incremental advance",
			prev:     existing,
			args:     `{"advance":true}`,
			wantText: "Step #1 completed; now on #2: Update tests.",
			wantDisp: &domain.TodoDisplay{
				Action: domain.TodoActionAdvance,
				Todos: []domain.TodoItem{
					{Content: "Inspect auth handler", Status: domain.TodoCompleted},
					{Content: "Update tests", Status: domain.TodoInProgress},
					{Content: "Run verify", Status: domain.TodoPending},
				},
				Active:    &domain.TodoDisplayStep{Step: 2, Content: "Update tests"},
				Started:   &domain.TodoDisplayStep{Step: 2, Content: "Update tests"},
				Completed: []domain.TodoDisplayStep{{Step: 1, Content: "Inspect auth handler"}},
			},
		},
		{
			name:     "incremental advance completes last step",
			prev:     []tool.TodoItem{{Content: "Verify", Status: tool.TodoInProgress}},
			args:     `{"advance":true}`,
			wantText: "Plan completed (1 step). Write your closing response to the user now.",
			wantDisp: &domain.TodoDisplay{
				Action:    domain.TodoActionComplete,
				Todos:     []domain.TodoItem{{Content: "Verify", Status: domain.TodoCompleted}},
				Completed: []domain.TodoDisplayStep{{Step: 1, Content: "Verify"}},
			},
		},
		{
			name:     "out of order done keeping active step leaves started nil",
			prev:     existing,
			args:     `{"done":[2]}`,
			wantText: "Step #2 completed; now on #1: Inspect auth handler.",
			wantDisp: &domain.TodoDisplay{
				Action: domain.TodoActionUpdate,
				Todos: []domain.TodoItem{
					{Content: "Inspect auth handler", Status: domain.TodoInProgress},
					{Content: "Update tests", Status: domain.TodoCompleted},
					{Content: "Run verify", Status: domain.TodoPending},
				},
				Active:    &domain.TodoDisplayStep{Step: 1, Content: "Inspect auth handler"},
				Completed: []domain.TodoDisplayStep{{Step: 2, Content: "Update tests"}},
			},
		},
		{
			name:     "out of order done and start",
			prev:     existing,
			args:     `{"done":[2],"start":3}`,
			wantText: "Step #2 completed; now on #3: Run verify.",
			wantDisp: &domain.TodoDisplay{
				Action: domain.TodoActionUpdate,
				Todos: []domain.TodoItem{
					{Content: "Inspect auth handler", Status: domain.TodoPending},
					{Content: "Update tests", Status: domain.TodoCompleted},
					{Content: "Run verify", Status: domain.TodoInProgress},
				},
				Active:    &domain.TodoDisplayStep{Step: 3, Content: "Run verify"},
				Started:   &domain.TodoDisplayStep{Step: 3, Content: "Run verify"},
				Completed: []domain.TodoDisplayStep{{Step: 2, Content: "Update tests"}},
			},
		},
		{
			name:     "two in progress rejected",
			args:     `{"todos":[{"content":"a","status":"in_progress"},{"content":"b","status":"in_progress"}]}`,
			isError:  true,
			wantText: "at most one step may be in_progress at a time (got 2)",
		},
		{
			name:     "empty content",
			args:     `{"todos":[{"content":"","status":"pending"}]}`,
			isError:  true,
			wantText: "todo[0]: content cannot be empty",
		},
		{
			name:     "invalid status",
			args:     `{"todos":[{"content":"Do work","status":"cancelled"}]}`,
			isError:  true,
			wantText: "invalid status",
		},
		{
			name:     "empty args rejected",
			args:     `{}`,
			isError:  true,
			wantText: "provide todos to set the plan",
		},
		{
			name:     "combine todos and advance rejected",
			args:     `{"todos":[],"advance":true}`,
			isError:  true,
			wantText: "cannot combine todos with advance, done, or start",
		},
		{
			name:     "combine advance and done rejected with plan",
			prev:     existing,
			args:     `{"advance":true,"done":[1]}`,
			isError:  true,
			wantText: errText("cannot combine advance with done or start\n1. [in_progress] Inspect auth handler\n2. [pending] Update tests\n3. [pending] Run verify\n"),
		},
		{
			name:     "advance without plan rejected",
			args:     `{"advance":true}`,
			isError:  true,
			wantText: "no active plan to advance",
		},
		{
			name:     "out of range done echoes numbered plan",
			prev:     existing,
			args:     `{"done":[9]}`,
			isError:  true,
			wantText: errText("done step 9 out of range (1..3)\n1. [in_progress] Inspect auth handler\n2. [pending] Update tests\n3. [pending] Run verify\n"),
		},
		{
			name:     "same step in done and start rejected with plan",
			prev:     existing,
			args:     `{"done":[2],"start":2}`,
			isError:  true,
			wantText: errText("step 2 cannot be in both done and start\n1. [in_progress] Inspect auth handler\n2. [pending] Update tests\n3. [pending] Run verify\n"),
		},
		{
			name:     "broken json",
			args:     `{"todos":`,
			isError:  true,
			wantText: "arguments",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inv := e.inv(domain.ToolUpdatePlan, tc.args)
			inv.World = nil // update_plan needs no world
			inv.Todos = tc.prev
			o := e.exec(t, inv)
			wantText(t, o, tc.isError, tc.wantText)
			if tc.isError {
				if len(o.Display) != 0 {
					t.Fatalf("error outcome carried Display: %s", o.Display)
				}
				return
			}
			if text(o) != tc.wantText {
				t.Fatalf("result = %q, want exact %q", text(o), tc.wantText)
			}
			gotDisp := decodeTodoDisplay(t, o.Display)
			if !reflect.DeepEqual(gotDisp, *tc.wantDisp) {
				t.Fatalf("display = %#v, want %#v", gotDisp, *tc.wantDisp)
			}
		})
	}
}

// The model sees the concise prompt and optional {todos, advance, done, start}
// with todos items requiring only {content, status} (no activeForm).
func TestTodoWriteInfo(t *testing.T) {
	t.Parallel()
	e := generalEnv(t)
	snaps, _ := e.cat.Select(owner, allGroups)
	for _, snap := range snaps {
		if snap.Name != domain.ToolUpdatePlan {
			continue
		}
		for _, needle := range []string{
			"Keep the task list the app shows",
			"in the same message as another tool call",
			`{"todos": [...]}`,
			`{"advance": true}`,
			`{"done": [2], "start": 4}`,
		} {
			if !strings.Contains(snap.Desc, needle) {
				t.Fatalf("description lacks %q: %q", needle, snap.Desc)
			}
		}
		b := snap.ParamsJSON
		var s struct {
			Required   []string
			Properties map[string]struct {
				Type  string
				Items struct {
					Type       string
					Required   []string
					Properties map[string]struct{ Enum []string }
				}
			}
		}
		if err := json.Unmarshal(b, &s); err != nil {
			t.Fatal(err)
		}
		if len(s.Required) != 0 {
			t.Fatalf("top-level required = %v, want empty: %s", s.Required, b)
		}
		for _, k := range []string{"todos", "advance", "done", "start"} {
			if _, ok := s.Properties[k]; !ok {
				t.Fatalf("schema lacks top-level property %s: %s", k, b)
			}
		}
		items := s.Properties["todos"].Items
		if len(items.Properties) != 2 || len(items.Required) != 2 {
			t.Fatalf("todos.items schema = %s", b)
		}
		for _, k := range []string{"content", "status"} {
			if _, ok := items.Properties[k]; !ok {
				t.Fatalf("todos.items lacks %s: %s", k, b)
			}
		}
		if _, ok := items.Properties["activeForm"]; ok {
			t.Fatalf("todos.items still exposes activeForm: %s", b)
		}
		if got := strings.Join(items.Properties["status"].Enum, ","); got != "pending,in_progress,completed" {
			t.Fatalf("status enum = %s", got)
		}
		if s.Properties["advance"].Type != "boolean" ||
			s.Properties["done"].Type != "array" || s.Properties["done"].Items.Type != "integer" ||
			s.Properties["start"].Type != "integer" {
			t.Fatalf("incremental parameter types unexpected: %s", b)
		}
		return
	}
	t.Fatal("update_plan not selected")
}
