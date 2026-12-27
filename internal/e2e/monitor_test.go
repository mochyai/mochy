//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// Monitors on the desktop's own machine: two one-time monitors due a few
// seconds out, whose checks print nothing and "failed", and a third due
// later, inside the test's window. The quiet one ends done without waking
// the conversation; the other wakes it once with its output and exit code.
// In that woken run, before the third is due, the model stops it with
// TaskStop, which answers cancelled. The panel then lists all three with
// how they ended, and no other run started. Past the third one's due time
// nothing changes: no request upstream, the branch idle, the panel still
// says cancelled.
func TestMonitorWakesOnlyOnOutput(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	up := fakeoai.New(t)
	d := startDesktop(t, filepath.Join(t.TempDir(), "state"))
	preset := d.configure(up, "shell")
	soon := dueIn(6 * time.Second)
	// The woken run follows soon's fire by a few seconds; later leaves it a
	// wide margin to stop the monitor before it is due.
	later := dueIn(20 * time.Second)
	up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{
		monitorCall("call_quiet", "quiet", soon, "true"),
		monitorCall("call_loud", "loud", soon, "echo failed"),
		monitorCall("call_later", "later", later, "echo late"),
	}}, fakeoai.Text("set"))
	adm := d.newTree(preset, "watch these")
	if es := d.follow(adm, "").toEnd(t); text(es) != "set" {
		t.Fatalf("first turn = %q after %s", text(es), types(es))
	}
	ids := taskIDs(t, up.ChatRequests()[1].Body, "call_quiet", "call_loud", "call_later")
	up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "call_stop", Name: "TaskStop",
		Arguments: jsonArgs(map[string]any{"task_id": ids["call_later"]})}}}, fakeoai.Text("handled"))

	eventually(t, "every monitor ended and the branch idle", func() bool {
		s := d.monitorStatuses(adm.Tree)
		return s[ids["call_quiet"]] == "done" && s[ids["call_loud"]] == "done" && s[ids["call_later"]] == "cancelled" &&
			len(up.ChatRequests()) == 4 && !d.activity()[adm.Branch].Running
	})
	if !time.Now().Before(later) {
		t.Fatalf("the stop landed after the later monitor was due (%s); the check below would prove nothing", later)
	}

	reqs := up.ChatRequests()
	woken := string(reqs[2].Body)
	for _, want := range []string{`kind=\"monitor\"`, `id=\"` + ids["call_loud"] + `\"`, `fire=\"1\"`, `content=\"data\"`, `trust=\"untrusted\"`, `exit=\"0\"`, "failed", "look at loud"} {
		if !strings.Contains(woken, want) {
			t.Errorf("the woken run's request lacks %q", want)
		}
	}
	if strings.Contains(woken, ids["call_quiet"]+`\" fire=`) {
		t.Error("the quiet monitor delivered a notice")
	}
	want := `{"id":"` + ids["call_later"] + `","tool":"Monitor","status":"cancelled"}`
	if got := toolResults(t, reqs[3].Body)["call_stop"]; got != want {
		t.Fatalf("TaskStop result = %s, want %s", got, want)
	}

	// Had the stop not taken, the later monitor's check would print and
	// wake the branch within a few seconds of its due time.
	eventually(t, "a few seconds past the later monitor's due time", func() bool {
		return time.Now().After(later.Add(8 * time.Second))
	})
	if n := len(up.ChatRequests()); n != 4 {
		t.Fatalf("upstream chat requests = %d after the stopped monitor's due time, want 4", n)
	}
	if d.activity()[adm.Branch].Running {
		t.Fatal("the branch is running after the stopped monitor's due time")
	}
	if got := d.monitorStatuses(adm.Tree)[ids["call_later"]]; got != "cancelled" {
		t.Fatalf("the stopped monitor's status = %q, want cancelled", got)
	}
}

// A one-time monitor without a check command, due while the desktop is
// closed, fires once after the next start: the conversation is woken with
// its notice and the panel lists it done. A saved preset edit takes effect in
// that wake, while an uncommitted branch selection PUT (switching to chat)
// must not alter the background wake.
func TestMonitorMissedWhileClosedFiresAfterRestart(t *testing.T) {
	t.Parallel()
	if !supported() {
		t.Skip("desktop is built for darwin and linux only")
	}
	up := fakeoai.New(t)
	state := filepath.Join(t.TempDir(), "state")
	d := startDesktop(t, state)
	preset := d.configure(up, "shell")
	imageCalls := configureWakeImages(t, d.client)
	// The first turn and the drain must both finish before the monitor is
	// due, or the restart would prove nothing.
	at := dueIn(10 * time.Second)
	up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{monitorCall("call_mon", "reminder", at, "")}},
		fakeoai.Text("set"))
	adm := d.newTree(preset, "remind me")
	if es := d.follow(adm, "").toEnd(t); text(es) != "set" {
		t.Fatalf("first turn = %q after %s", text(es), types(es))
	}
	first := up.ChatRequests()[1].Body
	id := taskIDs(t, first, "call_mon")["call_mon"]
	if slices.Contains(wireToolNames(t, first), "generate_image") {
		t.Fatal("image generation already enabled before the branch edit")
	}
	var cur struct {
		Version int            `json:"version"`
		Spec    map[string]any `json:"spec"`
	}
	d.call(http.MethodGet, "/api/agents/"+preset, nil, http.StatusOK, &cur)
	cur.Spec["tool_groups"] = []string{"shell", "image"}
	cur.Spec["image_model"] = "branch-image"
	d.call(http.MethodPut, "/api/agents/"+preset, map[string]any{
		"version": cur.Version,
		"spec":    cur.Spec,
	}, http.StatusOK, nil)

	d.terminate()
	if !time.Now().Before(at) {
		t.Fatalf("the desktop stopped after the monitor was due (%s); the restart would prove nothing", at)
	}
	if n := len(up.ChatRequests()); n != 2 {
		t.Fatalf("upstream chat requests = %d before the restart, want 2", n)
	}
	eventually(t, "the monitor's due time to pass while the desktop is closed", func() bool {
		return time.Now().After(at.Add(time.Second))
	})
	// Omit the model argument: only the saved selection can override the default.
	up.Enqueue(fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
		ID: "draw", Name: "generate_image", Arguments: `{"prompt":"a dot"}`,
	}}}, fakeoai.Text("noted"))
	d = startDesktop(t, state)

	eventually(t, "the monitor done and the woken branch idle", func() bool {
		return d.monitorStatuses(adm.Tree)[id] == "done" && len(up.ChatRequests()) == 4 &&
			d.activity()[adm.Branch].idleWith("succeeded")
	})
	reqs := up.ChatRequests()
	if !slices.Contains(wireToolNames(t, reqs[2].Body), "generate_image") {
		t.Error("the woken run did not offer generate_image")
	}
	woken := string(reqs[2].Body)
	for _, want := range []string{`kind=\"monitor\"`, `id=\"` + id + `\"`, `fire=\"1\"`, `content=\"data\"`, `trust=\"untrusted\"`, "look at reminder"} {
		if !strings.Contains(woken, want) {
			t.Errorf("the woken run's request lacks %q", want)
		}
	}
	if n := strings.Count(woken, `<monitor-task>`); n != 1 {
		t.Errorf("the woken run's request carries the monitor's notice %d times, want once", n)
	}
	if got := toolResults(t, reqs[3].Body)["draw"]; imageCalls.Load() != 1 || !strings.Contains(got, "a single blue dot") {
		t.Fatalf("image requests = %d, tool result = %q", imageCalls.Load(), got)
	}
	d.checkReply(adm.Branch, "noted", "completed")
	if n := len(up.ChatRequests()); n != 4 {
		t.Fatalf("upstream chat requests = %d, want 4", n)
	}
}

// With only one image model the automatic fallback would hide a lost selection.
func configureWakeImages(t *testing.T, c *client) *atomic.Int32 {
	t.Helper()
	var calls atomic.Int32
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/images/generations", func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct{ Model, Prompt string }
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Model != "render-branch-image" || req.Prompt != "a dot" {
			t.Errorf("image request = %+v, %v; want render-branch-image and a dot", req, err)
		}
		w.Header().Set("Content-Type", "application/json")
		image := map[string]string{"b64_json": onePixelPNG, "revised_prompt": "a single blue dot"}
		if err := json.NewEncoder(w).Encode(map[string]any{"data": []map[string]string{image}}); err != nil {
			t.Error(err)
		}
	})
	up := httptest.NewServer(mux)
	t.Cleanup(up.Close)
	var ch struct{ ID string }
	c.call(http.MethodPost, "/api/channels", map[string]any{
		"name": "images", "base_url": up.URL + "/v1", "format": "openai",
		"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "test"},
	}, http.StatusCreated, &ch)
	for _, key := range []string{"default-image", "branch-image"} {
		var model struct {
			ID      string
			Version int
		}
		c.call(http.MethodPost, "/api/catalog", map[string]any{
			"key": key, "name": key, "capabilities": map[string]any{"in": []string{"text"}, "out": []string{"image"}},
		}, http.StatusCreated, &model)
		c.call(http.MethodPost, "/api/catalog/"+model.ID+"/bind", map[string]any{
			"version": model.Version, "channel": ch.ID, "upstream": "render-" + key,
		}, http.StatusOK, nil)
	}
	c.call(http.MethodPut, "/api/model/settings", map[string]any{"default_image_model": "default-image"}, http.StatusOK, nil)
	return &calls
}

// dueIn is a monitor's at, d from now, at the whole second the tool's
// RFC 3339 argument carries.
func dueIn(d time.Duration) time.Time {
	return time.Now().Add(d).UTC().Truncate(time.Second)
}

// monitorCall is a one-time Monitor call whose prompt is "look at <desc>";
// an empty command leaves the check out.
func monitorCall(id, desc string, at time.Time, command string) fakeoai.ToolCall {
	args := map[string]any{"description": desc, "prompt": "look at " + desc, "at": at.Format(time.RFC3339)}
	if command != "" {
		args["command"] = command
	}
	return fakeoai.ToolCall{ID: id, Name: "Monitor", Arguments: jsonArgs(args)}
}

// taskIDs reads the task id each Monitor call answered in a request body.
func taskIDs(t *testing.T, body []byte, calls ...string) map[string]string {
	t.Helper()
	results := toolResults(t, body)
	ids := map[string]string{}
	for _, call := range calls {
		var r struct {
			TaskID string `json:"task_id"`
		}
		if err := json.Unmarshal([]byte(results[call]), &r); err != nil || r.TaskID == "" {
			t.Fatalf("%s result %q: %v", call, results[call], err)
		}
		ids[call] = r.TaskID
	}
	return ids
}

// monitorStatuses is the tree's monitor panel: status by monitor id.
func (c *client) monitorStatuses(tree string) map[string]string {
	c.t.Helper()
	var out struct {
		Monitors []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"monitors"`
	}
	c.call(http.MethodGet, "/api/trees/"+tree+"/monitors", nil, http.StatusOK, &out)
	m := map[string]string{}
	for _, x := range out.Monitors {
		m[x.ID] = x.Status
	}
	return m
}
