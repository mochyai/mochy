//go:build e2e

package e2e

import (
	"net/http"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// configureTwo is configure on a model bound to two channels, first on a
// and then on b, named "first" and "second". It returns the preset and the
// two channels' ids.
func (c *client) configureTwo(a, b *fakeoai.Server) (preset, first, second string) {
	c.t.Helper()
	var m struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	c.call(http.MethodPost, "/api/catalog", map[string]any{
		"name": "Fake", "capabilities": map[string]any{
			"in": []string{"text"}, "out": []string{"text"}, "context_window": 128000, "max_output": 8192,
		},
	}, http.StatusCreated, &m)
	for i, ch := range []struct {
		name string
		up   *fakeoai.Server
	}{{"first", a}, {"second", b}} {
		var created struct {
			ID string `json:"id"`
		}
		c.call(http.MethodPost, "/api/channels", map[string]any{
			"name": ch.name, "base_url": ch.up.URL(), "format": "openai",
			"location": map[string]any{"kind": "server"}, "key": map[string]any{"plain": "sk-" + ch.name},
		}, http.StatusCreated, &created)
		c.call(http.MethodPost, "/api/catalog/"+m.ID+"/bind", map[string]any{
			"version": m.Version, "channel": created.ID, "upstream": upstreamModel,
		}, http.StatusOK, &m)
		if i == 0 {
			first = created.ID
		} else {
			second = created.ID
		}
	}
	var p struct {
		ID string `json:"id"`
	}
	c.call(http.MethodPost, "/api/agents", map[string]any{"id": "e2e",
		"spec": map[string]any{"name": "e2e", "instructions": "You are a test agent.", "model": m.ID,
			"mode": "chat", "tool_groups": []string{}, "skills": []string{}},
	}, http.StatusCreated, &p)
	return p.ID, first, second
}

// TestSwitchNowOnPeer (old channel_skip): the run's call hangs on A's
// first channel; the user's switch-now goes to B, which does not hold the
// run. It reaches A through the store's Hints, cuts the hung request and
// moves the call to the second channel, which serves; the run completes.
func TestSwitchNowOnPeer(t *testing.T) {
	t.Parallel()
	dsn := pgEngine.dsn(t)
	gate := fakeoai.NewGate()
	first := fakeoai.New(t, fakeoai.Reply{Content: []string{"never"}, Hold: gate, HoldBefore: 0})
	second := fakeoai.New(t, fakeoai.Text("from the second"))
	dir := t.TempDir()
	a := startServer(t, "A", dsn, filepath.Join(dir, "a"))
	b := startServer(t, "B", dsn, filepath.Join(dir, "b"))
	preset, _, _ := a.configureTwo(first, second)
	// B is frozen while the run is admitted, so A claims it.
	b.signal(syscall.SIGSTOP)
	adm := a.newTree(preset, "switch me")
	select {
	case <-gate.Reached():
	case <-time.After(10 * time.Second):
		b.signal(syscall.SIGCONT)
		t.Fatal("the first channel was never called")
	}
	b.signal(syscall.SIGCONT)
	s := a.follow(adm, "")
	defer s.close()
	var out map[string]string
	b.call(http.MethodPost, "/api/branches/"+adm.Branch+"/switch-channel", nil, http.StatusOK, &out)
	es := s.toEndBy(t, time.Now().Add(15*time.Second))
	if _, ok := out["channel"]; !ok {
		t.Fatalf("switch response = %v, want channel key", out)
	}
	b.checkCompleted(adm, es, "from the second")
	if n := len(second.Requests()); n != 1 {
		t.Fatalf("second channel called %d times, want once", n)
	}
	gate.Release()
}
