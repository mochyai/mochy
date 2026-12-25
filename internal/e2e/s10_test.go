//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// S10: desktop registers this host as the owner's machine, and a new
// conversation starts on it, mounted and focused: an exec_command call runs
// on this host without asking for a mount, and its output reaches the
// model.
func TestS10DesktopShellOnTheHost(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_sh", Name: "exec_command",
			Arguments: `{"cmd":"echo e2e-$((6*7))"}`}}},
		fakeoai.Text("ran it"))
	d := startDesktop(t, filepath.Join(t.TempDir(), "state"))
	preset := d.configure(up, "shell")
	adm := d.newTree(preset, "run the command")
	st := d.follow(adm, "")

	es := st.toEnd(t)
	if end := es[len(es)-1]; end.Type != "RUN_FINISHED" {
		t.Fatalf("run ended with %s after %s", end.Raw, types(es))
	}
	if got := text(es); got != "ran it" {
		t.Fatalf("final text = %q", got)
	}
	reqs := up.Requests()
	if len(reqs) != 2 {
		t.Fatalf("upstream calls = %d, want 2", len(reqs))
	}
	if !strings.Contains(string(reqs[1].Body), "Process exited with code 0\\nOutput:\\ne2e-42") {
		t.Fatalf("round 2 request lacks the exec_command result: %s", reqs[1].Body)
	}
	var env struct {
		Focus struct {
			Kind    string `json:"kind"`
			Machine string `json:"machine_id"`
		} `json:"focus"`
	}
	d.call(http.MethodGet, "/api/branches/"+adm.Branch+"/environment", nil, http.StatusOK, &env)
	if env.Focus.Kind != "machine" || env.Focus.Machine == "" {
		t.Fatalf("branch focus = %+v, want this host", env.Focus)
	}
	var q struct {
		Questions []json.RawMessage `json:"questions"`
	}
	d.call(http.MethodGet, "/api/runs/"+adm.Run+"/questions", nil, http.StatusOK, &q)
	if len(q.Questions) != 0 {
		t.Fatalf("questions = %s, want no mount approval", q.Questions)
	}
}

// task is a row of GET /api/trees/{tree}/tasks.
type task struct {
	ID     string `json:"id"`
	Call   string `json:"call_id"`
	Status string `json:"status"`
}

func (c *client) treeOf(branch string) string {
	c.t.Helper()
	if b, ok := c.activity()[branch]; ok && b.Tree != "" {
		return b.Tree
	}
	var m struct {
		Tree string `json:"tree_id"`
	}
	c.call(http.MethodGet, "/api/branches/"+branch+"/messages?limit=1", nil, http.StatusOK, &m)
	return m.Tree
}

func (c *client) tasks(branch string) map[string]task {
	c.t.Helper()
	var out struct {
		Tasks []task `json:"tasks"`
	}
	c.call(http.MethodGet, "/api/trees/"+c.treeOf(branch)+"/tasks", nil, http.StatusOK, &out)
	m := map[string]task{}
	for _, x := range out.Tasks {
		m[x.Call] = x
	}
	return m
}

// S10 restart (docs-3#81): background commands on the desktop's own
// machine outlive a drain and a restart. A first round runs on the
// machine; the second starts both commands. The new process's tools.await
// takes each over without starting it again: the one still counting ends
// with all its output in order and its own exit code, delivered to the
// model; the one still sleeping is stopped through the task list and its
// process is gone.
func TestS10BackgroundCommandSurvivesRestart(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	dir := t.TempDir()
	count := filepath.Join(dir, "starts")
	pidFile := filepath.Join(dir, "sleeper.pid")
	counter := `echo x >> ` + count + `; i=1; while [ $i -le 12 ]; do echo line-$i; i=$((i+1)); sleep 0.5; done; exit 7`
	sleeper := `echo $$ > ` + pidFile + `; exec sleep 600`
	gate := fakeoai.NewGate()
	up := fakeoai.New(t,
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_mount", Name: "exec_command", Arguments: `{"cmd":"true"}`}}, Hold: gate},
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
			{ID: "call_count", Name: "exec_command", Arguments: jsonArgs(map[string]any{"cmd": counter, "yield_time_ms": 1000})},
			{ID: "call_sleep", Name: "exec_command", Arguments: jsonArgs(map[string]any{"cmd": sleeper, "yield_time_ms": 500})},
		}},
		fakeoai.Text("started"), fakeoai.Text("noted"), fakeoai.Text("noted"), fakeoai.Text("noted"))
	state := filepath.Join(dir, "state")
	d := startDesktop(t, state)
	preset := d.configure(up, "shell")
	adm := d.newTree(preset, "run both")
	st := d.follow(adm, "")
	reached(t, gate)
	gate.Release()
	if es := st.toEnd(t); text(es) != "started" {
		t.Fatalf("first turn = %q after %s", text(es), types(es))
	}
	var ts map[string]task
	eventually(t, "both commands in the background", func() bool {
		ts = d.tasks(adm.Branch)
		return ts["call_count"].Status == "running" && ts["call_sleep"].Status == "running"
	})
	pid, err := strconv.Atoi(strings.TrimSpace(string(must(os.ReadFile(pidFile)))))
	if err != nil {
		t.Fatal(err)
	}

	d.terminate()
	d = startDesktop(t, state)

	eventually(t, "the counter's end", func() bool { return d.tasks(adm.Branch)["call_count"].Status == "failed" })
	var notice string
	eventually(t, "the counter's notice upstream", func() bool {
		for _, r := range up.Requests() {
			if b := string(r.Body); strings.Contains(b, "Process exited with code 7") {
				notice = b
				return true
			}
		}
		return false
	})
	// The request after the notice holds the receipt (the output read
	// before the yield) and the notice (the rest): every line once.
	if !strings.Contains(notice, "Process running with session ID "+ts["call_count"].ID) {
		t.Fatalf("the request with the notice lacks the receipt: %s", notice)
	}
	seen := lines(notice)
	for i := 1; i <= 12; i++ {
		if n := seen["line-"+strconv.Itoa(i)]; n != 1 {
			t.Fatalf("line-%d seen %d times across the receipt and the notice, want once:\n%s", i, n, notice)
		}
	}
	if starts := strings.Count(string(must(os.ReadFile(count))), "x"); starts != 1 {
		t.Fatalf("the counter started %d times, want once", starts)
	}

	d.call(http.MethodPost, "/api/trees/"+adm.Tree+"/tasks/"+ts["call_sleep"].ID+"/cancel", nil, http.StatusOK, nil)
	eventually(t, "the sleeper's end", func() bool { return d.tasks(adm.Branch)["call_sleep"].Status == "cancelled" })
	eventually(t, "the sleeper's process to go", func() bool { return syscall.Kill(pid, 0) != nil })
}

// lines counts each line-N token in s.
func lines(s string) map[string]int {
	m := map[string]int{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == '\\' || r == '"' || r == ' ' || r == '\n' }) {
		if strings.HasPrefix(f, "nline-") {
			f = f[1:]
		}
		if strings.HasPrefix(f, "line-") {
			m[f]++
		}
	}
	return m
}

func jsonArgs(v map[string]any) string { return string(must(json.Marshal(v))) }

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}
