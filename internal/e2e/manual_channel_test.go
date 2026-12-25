//go:build e2e

package e2e

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// A user who switches channels by hand: the run spends its only channel,
// stops with channel_failed (run_stopped before RUN_ERROR) and does not
// move on by itself. A continue that switches to the second channel serves
// there, and because the switch is the user's, their next message stays on
// that channel. With the switch turned off again, the next run starts from
// the top of the chain. The continue is admitted by the process that did
// not hold the stopped run.
func TestManualStopContinueOverHTTP(t *testing.T) {
	t.Parallel()
	dsn, dir := pgEngine.dsn(t), t.TempDir()
	first, second := fakeoai.New(t), fakeoai.New(t)
	holder := startServer(t, "holder", dsn, filepath.Join(dir, "holder"))
	via := startServer(t, "via", dsn, filepath.Join(dir, "via"))
	t.Cleanup(func() { via.signal(syscall.SIGCONT) })
	preset, firstKey, secondKey := holder.configureTwo(first, second)
	holder.call(http.MethodPut, "/api/model/settings", map[string]any{"manual_channel_switch": true}, http.StatusOK, nil)

	// The first channel's stored key no longer opens: the call gives the
	// channel up without a round trip, which is a spent channel at once.
	restoreKey := corruptChannelKey(t, dsn, firstKey)

	// The via process is frozen while the run is admitted, so the holder
	// runs it; it is let go once the run has stopped.
	via.signal(syscall.SIGSTOP)
	adm := holder.newTree(preset, "go")
	stopped := holder.follow(adm, "").toEnd(t)
	via.signal(syscall.SIGCONT)
	if end := stopped[len(stopped)-1].Type; end != "RUN_ERROR" {
		t.Fatalf("the run ended with %s, want RUN_ERROR", end)
	}
	stopAt := -1
	for i, f := range stopped {
		if f.Type == "CUSTOM" && f.Name == "run_stopped" {
			stopAt = i
			var v struct {
				Kind       string `json:"kind"`
				ProviderID string `json:"provider_id"`
			}
			if err := json.Unmarshal(f.Value, &v); err != nil {
				t.Fatalf("run_stopped %s: %v", f.Value, err)
			}
			if v.Kind != "channel_failed" || v.ProviderID != firstKey {
				t.Fatalf("run_stopped = %+v", v)
			}
		}
	}
	if stopAt < 0 || stopAt != len(stopped)-2 {
		t.Fatalf("run_stopped at %d of %d: %v", stopAt, len(stopped), stopped)
	}
	var list struct {
		Trees map[string]struct {
			Branches []listed `json:"branches"`
		} `json:"trees"`
	}
	holder.call(http.MethodGet, "/api/activity/list", nil, http.StatusOK, &list)
	var branch string
	for _, tr := range list.Trees {
		for _, b := range tr.Branches {
			if b.Branch == adm.Branch {
				branch = b.Branch
			}
		}
	}
	if branch == "" {
		t.Fatal("the stopped run's branch is not listed")
	}
	if n := len(first.ChatRequests()); n != 0 {
		t.Fatalf("the broken channel was called %d times, want none", n)
	}

	// The user switches to the second channel on the other process, which
	// continues the branch there.
	second.Enqueue(fakeoai.Text("from the second"))
	var switchedAdm admission
	via.call(http.MethodPost, "/api/branches/"+branch+"/continue", map[string]any{
		"key":            key(),
		"switch_channel": true,
		"channel":        secondKey,
		"agent":          map[string]any{"preset_id": preset},
	}, http.StatusAccepted, &switchedAdm)
	switched := via.follow(switchedAdm, "").toEnd(t)
	requireReply(t, switched, "from the second")
	if n := len(second.ChatRequests()); n != 1 {
		t.Fatalf("the second channel was called %d times, want once", n)
	}

	// The user chose this channel: their next message stays on it.
	second.Enqueue(fakeoai.Text("still the second"))
	next := via.follow(via.send(branch, preset, "more"), "").toEnd(t)
	requireReply(t, next, "still the second")
	if n := len(second.ChatRequests()); n != 2 {
		t.Fatalf("the second channel was called %d times, want twice", n)
	}
	if n := len(first.ChatRequests()); n != 0 {
		t.Fatalf("the first channel was called %d times while switched away", n)
	}

	// Switching by hand off again, default stickiness keeps the branch on the
	// recently served non-primary channel within its cache TTL; turning
	// stickiness off makes the next run start from the top once its key is
	// restored.
	restoreKey()
	via.call(http.MethodPut, "/api/model/settings", map[string]any{"manual_channel_switch": false}, http.StatusOK, nil)
	second.Enqueue(fakeoai.Text("sticky second"))
	sticky := via.follow(via.send(branch, preset, "sticky"), "").toEnd(t)
	requireReply(t, sticky, "sticky second")
	if n := len(second.ChatRequests()); n != 3 {
		t.Fatalf("the second channel was called %d times, want three times", n)
	}
	if n := len(first.ChatRequests()); n != 0 {
		t.Fatalf("the first channel was called %d times during sticky window, want none", n)
	}

	via.call(http.MethodPut, "/api/routing-policy", map[string]any{"sticky_ttl_sec": 0}, http.StatusOK, nil)
	first.Enqueue(fakeoai.Text("from the top"))
	auto := via.follow(via.send(branch, preset, "auto"), "").toEnd(t)
	requireReply(t, auto, "from the top")
	if n := len(first.ChatRequests()); n != 1 {
		t.Fatalf("the first channel was called %d times, want once", n)
	}
}
