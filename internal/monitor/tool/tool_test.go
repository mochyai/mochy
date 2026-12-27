package tool_test

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/execenv"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/llm"
	"github.com/mochyai/mochy/internal/monitor/domain"
	monitortool "github.com/mochyai/mochy/internal/monitor/tool"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsapp "github.com/mochyai/mochy/internal/tools/app"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

func TestMonitorToolParameters(t *testing.T) {
	for _, tc := range []struct {
		name     string
		fields   string
		required string
	}{
		{toolsdomain.ToolMonitor, "at command cron description expires_in_ms interval_ms prompt recurring timezone", "description prompt"},
		{toolsdomain.ToolMonitorList, "", ""},
		{toolsdomain.ToolMonitorOutput, "from max_bytes task_id", "from task_id"},
	} {
		info := infoOf(t, tc.name)
		sc, err := info.ParamsOneOf.ToJSONSchema()
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(sc)
		if err != nil {
			t.Fatal(err)
		}
		var schema struct {
			Properties map[string]json.RawMessage
			Required   []string
		}
		if err := json.Unmarshal(data, &schema); err != nil {
			t.Fatal(err)
		}
		slices.Sort(schema.Required)
		if !slices.Equal(slices.Sorted(maps.Keys(schema.Properties)), strings.Fields(tc.fields)) ||
			!slices.Equal(schema.Required, strings.Fields(tc.required)) {
			t.Fatalf("%s schema: %s", tc.name, data)
		}
	}
}

// Monitor is a shell tool that does not need a world by its traits: one
// without a command runs on a branch with no environment; its
// CompatVersion moved to 2 when a command alone became a stream, to 3
// when cron came, and to 4 when recurring became schedule-only, so open
// epochs bake it again. MonitorList is in every run; MonitorOutput stays
// in the shell group alongside Monitor. All are safe to dispatch again.
func TestMonitorToolTraits(t *testing.T) {
	want := map[string]tool.Traits{
		toolsdomain.ToolMonitor: {Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes,
			Group: toolsapp.GroupShell, NoSpill: true, CompatVersion: 4},
		toolsdomain.ToolMonitorList: {Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes,
			Group: toolsapp.GroupShell, NoSpill: true, EveryRun: true},
		toolsdomain.ToolMonitorOutput: {Idempotent: tool.Yes, Yieldable: tool.No, ConcurrentSafe: tool.Yes,
			Group: toolsapp.GroupShell, NoSpill: true},
	}
	tools := monitortool.Tools(nil)
	if len(tools) != len(want) {
		t.Fatalf("%d tools, want %d", len(tools), len(want))
	}
	for _, tl := range tools {
		info, err := tl.Info(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		got := tl.Traits()
		w, ok := want[info.Name]
		if !ok || got.Idempotent != w.Idempotent || got.Yieldable != w.Yieldable || got.ConcurrentSafe != w.ConcurrentSafe ||
			got.Group != w.Group || got.NoSpill != w.NoSpill || got.EveryRun != w.EveryRun || got.Needs != (tool.Needs{}) ||
			got.Defers != w.Defers || len(got.Modes) != 0 || got.CompatVersion != w.CompatVersion {
			t.Errorf("%s traits = %+v, want %+v", info.Name, got, w)
		}
	}
}

// The descriptions and parameter schemas carry every rule of the check
// command, stream, schedule and output reader the model needs, never name
// timeout_ms (whose meaning in other agents would expire a monitor within
// minutes), and stay within their serialized byte budgets.
func TestMonitorDescriptionCarriesItsRules(t *testing.T) {
	type serializedTool struct {
		text  string
		bytes int
	}
	inspect := func(name string) serializedTool {
		t.Helper()
		info := infoOf(t, name)
		sc, err := info.ParamsOneOf.ToJSONSchema()
		if err != nil {
			t.Fatal(err)
		}
		b, err := json.Marshal(struct {
			Desc   string `json:"desc"`
			Params any    `json:"params"`
		}{Desc: info.Desc, Params: sc})
		if err != nil {
			t.Fatal(err)
		}
		var sb strings.Builder
		sb.WriteString(info.Desc)
		for pair := sc.Properties.Oldest(); pair != nil; pair = pair.Next() {
			sb.WriteByte('\n')
			sb.WriteString(pair.Value.Description)
		}
		return serializedTool{text: sb.String(), bytes: len(b)}
	}

	mon := inspect(toolsdomain.ToolMonitor)
	for _, want := range []string{
		"TaskStop(task_id)",
		"after compaction",
		"never relative text",
		"interval_ms",
		"cron",
		"time_zone_defaulted",
		"next_fire_at",
		"run `date`",
		"For interval_ms and cron only (default true)",
		"Omit for at and streams (command alone), which already run once",
		"pass larger if first fire is >7d out",
		"ask before installing software, deleting files, or changing global config",
		"type=user_machine",
		"curl -s",
		"2>/dev/null",
		"60s timeout",
		"no loop, sleep, or --watch",
		"Empty/whitespace output is quiet",
		"identical to the last event is skipped",
		"not timestamps",
		"Exit 126/127",
		"1 MiB",
		"5 in a row end the monitor",
		"grep --line-buffered",
		"fflush()",
		"sed -u",
		"head",
		"at most 80 characters",
		"reference active skills by name",
		"600000",
		">= 10 minutes between ticks",
		"RFC 3339",
		"5-field wall-clock cron",
		"IANA time zone",
		"2592000000",
		"604800000",
	} {
		if !strings.Contains(mon.text, want) {
			t.Errorf("Monitor schema lacks %q", want)
		}
	}
	if strings.Contains(mon.text, "timeout_ms") {
		t.Error("Monitor schema names timeout_ms")
	}

	list := inspect(toolsdomain.ToolMonitorList)
	for _, want := range []string{"TaskStop", "24 hours", "status", "last error"} {
		if !strings.Contains(list.text, want) {
			t.Errorf("MonitorList schema lacks %q", want)
		}
	}

	out := inspect(toolsdomain.ToolMonitorOutput)
	for _, want := range []string{"byte offset", "Returns {from, to, text}", "16384", "65536"} {
		if !strings.Contains(out.text, want) {
			t.Errorf("MonitorOutput schema lacks %q", want)
		}
	}

	for _, tc := range []struct {
		name     string
		got      int
		maxBytes int
	}{
		{toolsdomain.ToolMonitor, mon.bytes, 4200},
		{toolsdomain.ToolMonitorList, list.bytes, 350},
		{toolsdomain.ToolMonitorOutput, out.bytes, 550},
	} {
		if tc.got > tc.maxBytes {
			t.Errorf("%s serialized schema = %d bytes, want <= %d", tc.name, tc.got, tc.maxBytes)
		}
	}
}

// The result is the id TaskStop takes and the absolute times of the first
// tick and the expiry, in UTC with their milliseconds.
func TestMonitorReturnsItsIDAndAbsoluteTimes(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.open("o1", "t1", "b1")
		for _, c := range []struct{ args, next string }{
			{`{"description":"ci","prompt":"check ci","interval_ms":600000}`, "2026-12-04T09:10:00Z"},
			{`{"description":"ci","prompt":"check ci","at":"2026-12-04T17:30:00+08:00"}`, "2026-12-04T09:30:00Z"},
			{`{"description":"ci","prompt":"check ci","at":"2026-12-04T17:30:00.250+08:00"}`, "2026-12-04T09:30:00.25Z"},
		} {
			sc := f.scope("o1", "t1", "b1")
			got := ok(t, f.exec(sc, toolsdomain.ToolMonitor, c.args))
			id := string(domain.NewID(sc.Exec))
			want := `{"task_id":"` + id + `","next_fire_at":"` + c.next + `","expires_at":"2026-12-11T09:00:00Z"}`
			if got != want {
				t.Errorf("%s: result %s, want %s", c.args, got, want)
			}
			if !toolrt.IsMonitorTaskID(id) {
				t.Errorf("id %s is not in the form TaskStop routes", id)
			}
		}
		if n := len(f.list("o1", "t1")); n != 3 {
			t.Fatalf("%d monitors, want 3", n)
		}
	})
}

// A cron monitor's result names the zone it runs in and gives its first
// firing on that zone's clock with the offset.
func TestMonitorCronNamesItsZone(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.open("o1", "t1", "b1")
		for _, c := range []struct{ args, want string }{
			{`{"description":"report","prompt":"write it","cron":"0 9 * * *"}`,
				`"next_fire_at":"2026-12-05T09:00:00+08:00","expires_at":"2026-12-11T09:00:00Z","time_zone":"Asia/Shanghai"}`},
			{`{"description":"report","prompt":"write it","cron":"0 9 * * *","timezone":"Europe/London"}`,
				`"next_fire_at":"2026-12-05T09:00:00Z","expires_at":"2026-12-11T09:00:00Z","time_zone":"Europe/London"}`},
			{`{"description":"report","prompt":"write it","cron":"0 9 * * *","timezone":"America/New_York"}`,
				`"next_fire_at":"2026-12-04T09:00:00-05:00","expires_at":"2026-12-11T09:00:00Z","time_zone":"America/New_York"}`},
		} {
			sc := f.scope("o1", "t1", "b1")
			got := ok(t, f.exec(sc, toolsdomain.ToolMonitor, c.args))
			if want := `{"task_id":"` + string(domain.NewID(sc.Exec)) + `",` + c.want; got != want {
				t.Errorf("%s: result %s, want %s", c.args, got, want)
			}
		}
	})
}

// A replay of the same call returns the monitor it created, whatever its
// arguments now, and creates nothing more.
func TestMonitorReplayReturnsTheOriginal(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.open("o1", "t1", "b1")
		sc := f.scope("o1", "t1", "b1")
		first := ok(t, f.exec(sc, toolsdomain.ToolMonitor, `{"description":"ci","prompt":"check ci","interval_ms":600000}`))
		again := ok(t, f.exec(sc, toolsdomain.ToolMonitor, `{"description":"other","prompt":"other","interval_ms":3600000}`))
		if again != first {
			t.Fatalf("replay = %s, want %s", again, first)
		}
		ms := f.list("o1", "t1")
		if len(ms) != 1 || ms[0].Description != "ci" || ms[0].Interval.Milliseconds() != 600000 {
			t.Fatalf("monitors after a replay: %+v", ms)
		}
	})
}

// Only a command needs the call's world: without one the monitor is made on
// a branch with no environment; with one and no world it is refused as
// exec_command is, and nothing is written; with a world, the command is
// pinned to it.
func TestMonitorCommandNeedsAWorld(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.open("o1", "t1", "b1")
		const withCommand = `{"description":"ci","prompt":"look","interval_ms":60000,"command":"gh run list"}`
		out := f.exec(f.scope("o1", "t1", "b1"), toolsdomain.ToolMonitor, withCommand)
		if got := text(t, out); !out.IsError || !strings.Contains(got, "needs an environment") {
			t.Fatalf("command without a world = %s (error %v), want the needs-an-environment error", got, out.IsError)
		}
		if ms := f.list("o1", "t1"); len(ms) != 0 {
			t.Fatalf("a refused monitor was written: %+v", ms)
		}

		ok(t, f.exec(f.scope("o1", "t1", "b1"), toolsdomain.ToolMonitor, `{"description":"remind","prompt":"look","at":"2026-12-04T10:00:00Z"}`))
		sc := f.scope("o1", "t1", "b1")
		sc.World = pinned
		ok(t, f.exec(sc, toolsdomain.ToolMonitor, withCommand))
		ms := f.list("o1", "t1")
		if len(ms) != 2 {
			t.Fatalf("monitors: %+v", ms)
		}
		for _, m := range ms {
			switch m.Description {
			case "remind":
				if m.HasCommand() || m.World != (execenv.Ref{}) {
					t.Errorf("the monitor without a command: %+v, want no world", m)
				}
			default:
				if m.Command != "gh run list" || m.World != pinned.ref || m.Machine != "" {
					t.Errorf("the command's monitor: %+v, want it pinned to %v", m, pinned.ref)
				}
			}
		}
	})
}

// A refused request is an error result that names what to change, and
// writes nothing.
func TestMonitorRefusalsWriteNothing(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.open("o1", "t1", "b1")
		for _, c := range []struct{ args, want string }{
			{`{"description":"d","prompt":"p"}`, "give exactly one of interval_ms"},
			{`{"description":"d","prompt":"p","interval_ms":600000,"at":"2026-12-04T10:00:00Z"}`, "give exactly one of interval_ms"},
			{`{"description":"  ","prompt":"p","interval_ms":600000}`, "description must not be empty"},
			{`{"description":"d","prompt":"","interval_ms":600000}`, "prompt must not be empty"},
			{`{"description":"d","prompt":"p","interval_ms":60000,"command":"  "}`, "command must not be blank"},
			{`{"description":"d","prompt":"p","interval_ms":60000}`, "the least for this monitor is 600000"},
			{`{"description":"d","prompt":"p","at":"2026-12-04T10:00:00Z","recurring":true}`, "at fires once; use interval_ms or cron to repeat"},
			{`{"description":"d","prompt":"p","command":"tail -f log","recurring":false}`, "stream (command alone) already runs once"},
			{`{"description":"d","prompt":"p","at":"2026-12-04 10:00"}`, "not an RFC 3339 time"},
			{`{"description":"d","prompt":"p","at":"2026-12-20T10:00:00Z"}`, "pass expires_in_ms of at least"},
			{`{"description":"d","prompt":"p","interval_ms":600000,"expires_in_ms":0}`, "it must be positive"},
			{`{"description":"d","prompt":"p","interval_ms":"600000"}`, "invalid Monitor arguments"},
			{`["not an object"]`, ""},
		} {
			sc := f.scope("o1", "t1", "b1")
			sc.World = pinned
			out := f.exec(sc, toolsdomain.ToolMonitor, c.args)
			if got := text(t, out); !out.IsError || !strings.Contains(got, c.want) {
				t.Errorf("%s = %s (error %v), want an error with %q", c.args, got, out.IsError, c.want)
			}
		}
		if ms := f.list("o1", "t1"); len(ms) != 0 {
			t.Fatalf("refused monitors were written: %+v", ms)
		}
	})
}

// A call without its scope, or without the lease its write is fenced by,
// is an error and writes nothing.
func TestMonitorWithoutScopeOrLease(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.open("o1", "t1", "b1")
		const args = `{"description":"d","prompt":"p","interval_ms":600000}`
		inv := monitortool.Tools(f.svc)[0].(llm.InvokableTool)
		if _, err := inv.InvokableRun(t.Context(), args); err == nil {
			t.Fatal("a call without a scope ran")
		}
		sc := f.scope("o1", "t1", "b1")
		sc.Lease = nil
		if out := f.exec(sc, toolsdomain.ToolMonitor, args); !out.IsError || !strings.Contains(text(t, out), "lease") {
			t.Fatalf("a call without a lease = %s", text(t, out))
		}
		if ms := f.list("o1", "t1"); len(ms) != 0 {
			t.Fatalf("monitors written without a lease: %+v", ms)
		}
	})
}

// MonitorList shows the calling tree's monitors only: its active ones,
// oldest first, then the ended ones with why they ended. It runs in chat
// mode too, and an empty list is an empty array.
func TestMonitorListShowsItsOwnTree(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		f.open("o1", "t1", "b1")
		f.open("o1", "t2", "b2")
		f.open("o2", "t3", "b3")
		f.open("o1", "t4", "b4")
		create := func(o kernel.OwnerID, tr kernel.TreeID, b kernel.BranchID, args string) string {
			t.Helper()
			var r struct {
				TaskID string `json:"task_id"`
			}
			if err := json.Unmarshal([]byte(ok(t, f.exec(f.scope(o, tr, b), toolsdomain.ToolMonitor, args))), &r); err != nil {
				t.Fatal(err)
			}
			return r.TaskID
		}
		a := create("o1", "t1", "b1", `{"description":"a","prompt":"p","interval_ms":600000}`)
		b := create("o1", "t1", "b1", `{"description":"b","prompt":"p","at":"2026-12-04T10:00:00Z"}`)
		create("o1", "t2", "b2", `{"description":"c","prompt":"p","interval_ms":600000}`)
		create("o2", "t3", "b3", `{"description":"d","prompt":"p","interval_ms":600000}`)
		f.end(b, domain.EndExpired)

		agent := f.scope("o1", "t1", "b1")
		agent.Selection = tool.Selection{Mode: "agent", Groups: []string{}}
		got := ok(t, f.exec(agent, toolsdomain.ToolMonitorList, ""))
		want := `{"monitors":[` +
			`{"task_id":"` + a + `","description":"a","schedule":"every 10m","has_command":false,"status":"active","fires":0,` +
			`"next_fire_at":"2026-12-04T09:10:00Z","expires_at":"2026-12-11T09:00:00Z"},` +
			`{"task_id":"` + b + `","description":"b","schedule":"at 2026-12-04T10:00:00Z","has_command":false,"status":"expired","fires":0}]}`
		if got != want {
			t.Fatalf("MonitorList = %s\nwant %s", got, want)
		}
		chat := f.scope("o1", "t1", "b1")
		chat.Selection = tool.Selection{Mode: "chat", Groups: []string{}}
		if res := f.exec(chat, toolsdomain.ToolMonitorList, "{}"); res.Err == nil {
			t.Fatalf("chat mode unexpectedly allowed MonitorList: %+v", res)
		}
		if got := ok(t, f.exec(f.scope("o1", "t4", "b4"), toolsdomain.ToolMonitorList, "{}")); got != `{"monitors":[]}` {
			t.Fatalf("MonitorList of a tree without monitors = %s", got)
		}
		other := ok(t, f.exec(f.scope("o2", "t1", "b1"), toolsdomain.ToolMonitorList, "{}"))
		if other != `{"monitors":[]}` {
			t.Fatalf("another owner's MonitorList on the same tree = %s", other)
		}
	})
}

func infoOf(t *testing.T, name string) *llm.ToolInfo {
	t.Helper()
	for _, tl := range monitortool.Tools(nil) {
		info, err := tl.Info(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if info.Name == name {
			return info
		}
	}
	t.Fatalf("no tool %s", name)
	return nil
}
