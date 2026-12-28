package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/run/httpapi"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

type server struct {
	*httptest.Server
	w *world
}

// servers runs fn with a server on each engine.
func servers(t *testing.T, fn func(t *testing.T, s *server)) {
	matrix.Run(t, migrations, func(t *testing.T, db store.DB) { fn(t, newServer(t, db)) })
}

// newServer serves the routes on db's stores, seeded, with the Principal
// named by X-Owner.
func newServer(t *testing.T, db store.DB) *server {
	w := newWorld(t, db)
	w.seed(t)
	admission := app.NewAdmission(w.runs, w.Stores.Conversation, config{}, w.Stores, images{}, images{})
	stop := app.NewStopByKey(w.runs, turns{w}.Do, stopper{w})
	h := http.NewServeMux()
	httpapi.Register(h, httpapi.UseCases{
		Admission: admission,
		SendNow:   app.NewSendNow(admission),
		Queries:   app.NewQueries(w.runs),
		Stop:      stop,
		Delete:    app.NewDeleteBranch(w.DeleteDeps()),
	})
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		if o := r.Header.Get("X-Owner"); o != "" {
			r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: kernel.OwnerID(o)}))
		}
		h.ServeHTTP(rw, r)
	}))
	t.Cleanup(srv.Close)
	return &server{Server: srv, w: w}
}

type reply struct {
	Code int
	Body map[string]any
}

func (s *server) do(t *testing.T, method, path, owner, body string) reply {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), method, s.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	if owner != "" {
		req.Header.Set("X-Owner", owner)
	}
	res, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var out reply
	out.Code = res.StatusCode
	if res.StatusCode == http.StatusNoContent {
		return out
	}
	if err := json.NewDecoder(res.Body).Decode(&out.Body); err != nil {
		t.Fatalf("%s %s: decode: %v", method, path, err)
	}
	return out
}

func msgBody(key string) string {
	return fmt.Sprintf(`{"key":%q,"message":{"content":"hi"}}`, key)
}

// TestConcurrentSend: concurrent sends with distinct keys to one idle
// branch admit exactly one run; every other message is queued for it.
// The admitted run's own message is in history, not the inbox.
func TestConcurrentSend(t *testing.T) {
	t.Parallel()
	servers(t, func(t *testing.T, s *server) { concurrentSend(t, s) })
}

func concurrentSend(t *testing.T, s *server) {
	const n = 16
	replies := make([]reply, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			replies[i] = s.do(t, "POST", "/branches/b1/messages", "o1", msgBody(fmt.Sprintf("k%d", i)))
		}()
	}
	wg.Wait()
	admitted := 0
	for i, r := range replies {
		if r.Code != http.StatusAccepted {
			t.Fatalf("send %d: %d %v", i, r.Code, r.Body)
		}
		if r.Body["queued"] == false {
			admitted++
			if r.Body["run"] == nil || r.Body["exec"] == nil {
				t.Errorf("admitted reply without run or exec: %v", r.Body)
			}
		}
	}
	if runs := s.active(t, "o1"); admitted != 1 || runs != 1 {
		t.Fatalf("admitted %d replies and %d runs, want 1 and 1", admitted, runs)
	}
	// The admitted run's message is in history.
	if q := s.queue(t, "b1"); len(q) != n-1 {
		t.Fatalf("inbox holds %d messages, want %d", len(q), n-1)
	}
}

// TestRoutes runs one scripted session; steps depend on earlier ones.
func TestRoutes(t *testing.T) {
	t.Parallel()
	servers(t, func(t *testing.T, s *server) { routes(t, s) })
}

func routes(t *testing.T, s *server) {
	userNo := s.rowNo(t, "b1", 0)
	first := s.do(t, "POST", "/branches/b1/messages", "o1", msgBody("k1"))
	if first.Code != http.StatusAccepted || first.Body["queued"] != false {
		t.Fatalf("first send: %d %v", first.Code, first.Body)
	}
	run := first.Body["run"].(string)
	for _, c := range []struct {
		name, method, path, owner, body string
		code                            int
		want                            map[string]any
	}{
		{"replay", "POST", "/branches/b1/messages", "o1", msgBody("k1"), 202, map[string]any{"run": run, "replayed": true}},
		{"key reused with other input", "POST", "/branches/b1/messages", "o1",
			`{"key":"k1","message":{"content":"other"}}`, 409, nil},
		{"busy branch queues", "POST", "/branches/b1/messages", "o1", msgBody("k2"), 202,
			map[string]any{"queued": true, "replayed": false, "item": itemOf("o1", "k2")}},
		{"queued replay", "POST", "/branches/b1/messages", "o1", msgBody("k2"), 202,
			map[string]any{"queued": true, "replayed": true, "item": itemOf("o1", "k2")}},
		{"no principal", "POST", "/branches/b1/messages", "", msgBody("k3"), 401, nil},
		{"deleted branch", "POST", "/branches/gone/messages", "o1", msgBody("k3"), 404, nil},
		{"bad branch id", "POST", "/branches/a:b/messages", "o1", msgBody("k3"), 400, nil},
		{"client role refused", "POST", "/branches/b1/messages", "o1",
			`{"key":"k3","message":{"role":"system","content":"x"}}`, 400, nil},
		{"image part refused", "POST", "/branches/b1/messages", "o1",
			`{"key":"k3","message":{"parts":[{"t":"text","text":"hi"},{"t":"image","url":"https://x/y.png"}]}}`, 400, nil},
		{"send-now image part refused", "POST", "/branches/b1/send-now", "o1",
			`{"key":"n2","message":{"parts":[{"t":"image"}]}}`, 400, nil},
		{"empty message", "POST", "/branches/b1/messages", "o1", `{"key":"empty","message":{}}`, 202, map[string]any{"queued": true}},
		{"server key namespace", "POST", "/branches/b1/messages", "o1", msgBody("wake:x"), 400, nil},
		{"key over 256 bytes", "POST", "/branches/b1/messages", "o1", msgBody(strings.Repeat("k", 257)), 400, nil},
		{"trailing data", "POST", "/branches/b1/messages", "o1", msgBody("k3") + "{}", 400, nil},
		{"get own run", "GET", "/runs/" + run, "o1", "", 200,
			map[string]any{"id": run, "status": "running", "kind": "user", "mode": "agent", "branch": "b1", "root": run}},
		{"get foreign run", "GET", "/runs/" + run, "o2", "", 404, nil},
		{"continue busy", "POST", "/branches/b1/continue", "o1", `{"key":"c1"}`, 409, nil},
		{"send-now busy", "POST", "/branches/b1/send-now", "o1", msgBody("n1"), 202,
			map[string]any{"run": run, "queued": true}},
		{"new tree", "POST", "/trees", "o1", msgBody("t1"), 202, map[string]any{"queued": false}},
		{"new tree mount and environment conflict", "POST", "/trees", "o1",
			`{"key":"t-conflict","mount":"m-1","environment":{"machine_ids":["m-1"]},"message":{"content":"hi"}}`, 400, nil},
		{"new tree bad machine id in environment", "POST", "/trees", "o1",
			`{"key":"t-bad-env","environment":{"machine_ids":["a:b"]},"message":{"content":"hi"}}`, 400, nil},
		{"fork", "POST", "/trees/t1/fork", "o1", `{"key":"f1","from":"n2","message":{"content":"x"}}`, 202,
			map[string]any{"tree": "t1", "queued": false}},
		{"fork without node", "POST", "/trees/t1/fork", "o1", msgBody("f2"), 400, nil},
		{"fork by number", "POST", "/trees/t1/fork", "o1", fmt.Sprintf(`{"key":"f3","from_no":%d,"message":{"content":"x"}}`, userNo), 202,
			map[string]any{"tree": "t1", "queued": false}},
		{"fork from root", "POST", "/trees/t1/fork", "o1", `{"key":"f4","from_root":true,"message":{"content":"x"}}`, 202,
			map[string]any{"tree": "t1", "queued": false}},
		{"fork with two points", "POST", "/trees/t1/fork", "o1", `{"key":"f5","from":"n2","from_no":1,"message":{"content":"x"}}`, 400, nil},
		{"regenerate", "POST", "/branches/b1/regenerate", "o1", `{"key":"g1"}`, 202,
			map[string]any{"tree": "t1", "queued": false}},
		{"regenerate replay", "POST", "/branches/b1/regenerate", "o1", `{"key":"g1"}`, 202,
			map[string]any{"tree": "t1", "replayed": true}},
		{"regenerate another tree", "POST", "/branches/b1/regenerate", "o1", `{"key":"g2","tree":"t9"}`, 403, nil},
		{"regenerate deleted branch", "POST", "/branches/gone/regenerate", "o1", `{"key":"g3"}`, 404, nil},
		{"regenerate negative anchor", "POST", "/branches/b1/regenerate", "o1", `{"key":"g4","at_no":-1}`, 400, nil},
	} {
		got := s.do(t, c.method, c.path, c.owner, c.body)
		if got.Code != c.code {
			t.Errorf("%s: status %d, want %d (%v)", c.name, got.Code, c.code, got.Body)
			continue
		}
		for k, v := range c.want {
			if got.Body[k] != v {
				t.Errorf("%s: %s = %v, want %v", c.name, k, got.Body[k], v)
			}
		}
	}
	if q := s.queue(t, "b1"); !hasSendNow(q, itemOf("o1", "n1")) {
		t.Errorf("send-now queued no SendNow turn: %d items", len(q))
	}

	active := s.do(t, "GET", "/runs/active?tree=t1", "o1", "")
	if runs := active.Body["runs"].([]any); active.Code != 200 || len(runs) != 5 {
		t.Fatalf("active in t1: %d %v", active.Code, active.Body)
	}
	if other := s.do(t, "GET", "/runs/active", "o2", ""); len(other.Body["runs"].([]any)) != 0 {
		t.Fatalf("o2 sees %v", other.Body)
	}

	s.w.end(t, kernel.RunID(run), domain.Completed())
	// The status is the root's: ended, with the run's outcome.
	if v := s.do(t, "GET", "/runs/"+run, "o1", ""); v.Body["status"] != "ended" ||
		v.Body["outcome"].(map[string]any)["kind"] != "completed" {
		t.Fatalf("ended run = %v", v.Body)
	}
	if got := s.do(t, "POST", "/branches/b1/continue", "o1", `{"key":"c2"}`); got.Code != 409 {
		t.Fatalf("continue after completed: %d, want 409", got.Code)
	}
	// b2 ends on its user node, so it can continue.
	got := s.do(t, "POST", "/branches/b2/continue", "o1", `{"key":"c3"}`)
	if got.Code != 202 || got.Body["queued"] != false || got.Body["run"] == run {
		t.Fatalf("continue after stopped: %d %v", got.Code, got.Body)
	}
	if v := s.do(t, "GET", "/runs/"+got.Body["run"].(string), "o1", ""); v.Body["kind"] != "continue" {
		t.Fatalf("continue run kind = %v", v.Body["kind"])
	}
}

// TestStopByKey: a stop names the caller's own key; a stop of a key never
// admitted is recorded on its derived root execution, and a receipt
// already delivered is 409.
func TestStopByKey(t *testing.T) {
	t.Parallel()
	servers(t, func(t *testing.T, s *server) { stopByKey(t, s) })
}

func stopByKey(t *testing.T, s *server) {
	if r := s.do(t, "POST", "/runs/stop", "o1", `{"key":"k1"}`); r.Code != http.StatusNoContent {
		t.Fatalf("stop = %+v", r)
	}
	if got := s.w.stopped; len(got) != 1 || got[0] != domain.UserRootExec("o1", "k1") {
		t.Fatalf("stopped %v, want the derived root of k1", got)
	}
	s.w.claimed["k2"] = true
	if r := s.do(t, "POST", "/runs/stop", "o1", `{"key":"k2"}`); r.Code != http.StatusConflict {
		t.Fatalf("stop of a delivered receipt = %+v, want 409", r)
	}
	if r := s.do(t, "POST", "/runs/stop", "o1", `{"key":"wake:x"}`); r.Code != http.StatusBadRequest {
		t.Fatalf("bad key = %+v, want 400", r)
	}
	if r := s.do(t, "POST", "/runs/stop", "", `{"key":"k1"}`); r.Code != http.StatusUnauthorized {
		t.Fatalf("no principal = %+v, want 401", r)
	}
}

// active is the number of owner's active runs.
func (s *server) active(t *testing.T, owner kernel.OwnerID) int {
	t.Helper()
	rs, err := s.w.runs.ListActive(context.Background(), owner)
	if err != nil {
		t.Fatal(err)
	}
	return len(rs)
}

// queue is b's pending turns.
func (s *server) queue(t *testing.T, b kernel.BranchID) []inboxdomain.Item {
	t.Helper()
	items, err := s.w.inbox.Queue(context.Background(), "o1", b)
	if err != nil {
		t.Fatal(err)
	}
	return items
}

// rowNo is the number of b's i-th visible node.
func (s *server) rowNo(t *testing.T, b kernel.BranchID, i int) int64 {
	t.Helper()
	h, err := s.w.conv.BranchRows(context.Background(), "o1", b)
	if err != nil || len(h.Rows) <= i {
		t.Fatalf("rows %+v, %v", h.Rows, err)
	}
	return h.Rows[i].No
}

// itemOf is the inbox receipt id of owner's key, as the JSON reply shows it.
func itemOf(owner kernel.OwnerID, key string) any {
	return string(inboxdomain.ItemIDFor(owner, inboxdomain.IdempotencyKey(key)))
}

func hasSendNow(items []inboxdomain.Item, id any) bool {
	for _, it := range items {
		if string(it.ID()) == id && it.Mode() == inboxdomain.SendNow {
			return true
		}
	}
	return false
}

// TestDeleteBranch: DELETE /branches/{id} deletes the caller's branch and
// stops its run; a deleted or missing branch is a success, so a repeated
// delete answers alike; another owner's branch is 404 and is not deleted.
func TestDeleteBranch(t *testing.T) {
	t.Parallel()
	servers(t, func(t *testing.T, s *server) { deleteBranch(t, s) })
}

func deleteBranch(t *testing.T, s *server) {
	first := s.do(t, "POST", "/branches/b1/messages", "o1", msgBody("d1"))
	if first.Code != http.StatusAccepted {
		t.Fatalf("send: %d %v", first.Code, first.Body)
	}
	run := first.Body["run"].(string)
	if got := s.do(t, "DELETE", "/branches/b1", "o2", ""); got.Code != 404 {
		t.Fatalf("another owner: status %d, want 404 (%v)", got.Code, got.Body)
	}
	if v := s.do(t, "GET", "/runs/"+run, "o1", ""); v.Body["status"] != string(app.StatusRunning) {
		t.Fatalf("another owner's delete touched the run: %v", v.Body)
	}
	for _, c := range []struct {
		name, path, owner string
		code              int
	}{
		{"no principal", "/branches/b1", "", 401},
		{"bad branch id", "/branches/a:b", "o1", 400},
		{"own branch", "/branches/b1", "o1", 204},
		{"deleted again", "/branches/b1", "o1", 204},
		{"deleted before", "/branches/gone", "o1", 204},
		{"missing", "/branches/nope", "o1", 204},
	} {
		if got := s.do(t, "DELETE", c.path, c.owner, ""); got.Code != c.code {
			t.Errorf("%s: status %d, want %d (%v)", c.name, got.Code, c.code, got.Body)
		}
	}
	if v := s.do(t, "GET", "/runs/"+run, "o1", ""); v.Body["status"] != string(app.StatusStopping) {
		t.Errorf("run on the deleted branch = %v, want stopping", v.Body)
	}
	if got := s.do(t, "POST", "/branches/b1/messages", "o1", msgBody("d2")); got.Code != 404 {
		t.Errorf("send to the deleted branch: %d, want 404", got.Code)
	}
}

func TestEmptyMessageStartsRun(t *testing.T) {
	t.Parallel()
	servers(t, func(t *testing.T, s *server) {
		out := s.do(t, "POST", "/branches/b1/messages", "o1", `{"key":"empty","message":{}}`)
		if out.Code != http.StatusAccepted || out.Body["queued"] != false {
			t.Fatalf("empty message: %d %v", out.Code, out.Body)
		}
		run, ok := out.Body["run"].(string)
		if !ok {
			t.Fatalf("missing run: %v", out.Body)
		}
		got := s.do(t, "GET", "/runs/"+run, "o1", "")
		if got.Code != http.StatusOK || got.Body["status"] != "running" {
			t.Fatalf("run: %d %v", got.Code, got.Body)
		}
	})
}
