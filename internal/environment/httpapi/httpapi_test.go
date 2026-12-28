package httpapi_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/environment/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

const (
	me    kernel.OwnerID = "owner-1"
	other kernel.OwnerID = "owner-2"
)

// fixture serves the routes over branch b-1 of me (machine m-1 mounted and
// focused) and b-2 of other; m-2 is mine and unmounted, m-old revoked, m-x
// another owner's.
func fixture(t *testing.T) (*branches, http.Handler) {
	t.Helper()
	b, repos := newRepos()
	mine := domain.NewBranchEnv("b-1", me, "t-1")
	if _, err := mine.AttachApproved(domain.MachineInfo{Machine: "m-1", Owner: me}, t0); err != nil {
		t.Fatal(err)
	}
	if err := mine.FocusMachine("m-1"); err != nil {
		t.Fatal(err)
	}
	b.rows["b-1"] = row{s: mine.Snapshot(), ver: 1}
	b.rows["b-2"] = row{s: domain.NewBranchEnv("b-2", other, "t-2").Snapshot(), ver: 1}
	ms := machines{
		"m-1": {Machine: "m-1", Owner: me}, "m-2": {Machine: "m-2", Owner: me},
		"m-old": {Machine: "m-old", Owner: me, Revoked: true}, "m-x": {Machine: "m-x", Owner: other},
	}
	clk := logicalclock.New(t0)
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{
		GetBranchEnv: app.NewGetBranchEnv(repos, allowAll, ms),
		SetFocus:     app.NewSetFocus(repos, allowAll),
		MountMachine: app.NewMountMachine(repos, allowAll, ms, clk),
		DetachMount:  app.NewDetachMount(repos, allowAll),
		Default:      app.NewOwnerDefault(repos, ms, app.SandboxPlan{}, clk),
		NotFound:     errNotFound,
	})
	return b, mux
}

func call(h http.Handler, method, path, body string, signedIn bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if signedIn {
		r = r.WithContext(identity.WithPrincipal(r.Context(), kernel.Principal{Owner: me}))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func TestGetBranchEnv(t *testing.T) {
	_, h := fixture(t)
	w := call(h, "GET", "/branches/b-1/environment", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	want := `{"branch_id":"b-1","tree_id":"t-1","trust":"personal","env_locked":false,"focus":{"kind":"machine","machine_id":"m-1"},` +
		`"mounts":[{"machine_id":"m-1","attached_at":"2026-10-30T09:00:00Z"}],"mounted_worlds":[]}`
	if strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("body = %s\nwant   %s", w.Body, want)
	}
}

func TestStatusCodes(t *testing.T) {
	for _, c := range []struct {
		name, method, path, body string
		signedOut                bool
		status                   int
		code                     string
	}{
		{"signed out", "GET", "/branches/b-1/environment", "", true, 401, "unauthorized"},
		{"missing branch", "GET", "/branches/b-9/environment", "", false, 404, "not_found"},
		{"foreign branch", "GET", "/branches/b-2/environment", "", false, 404, "not_found"},
		{"bad branch id", "GET", "/branches/b%20x/environment", "", false, 400, "bad_request"},
		{"mount foreign branch", "POST", "/branches/b-2/environment/mounts", `{"machine_id":"m-2"}`, false, 404, "not_found"},
		{"mount unknown machine", "POST", "/branches/b-1/environment/mounts", `{"machine_id":"m-9"}`, false, 404, "not_found"},
		{"mount foreign machine", "POST", "/branches/b-1/environment/mounts", `{"machine_id":"m-x"}`, false, 404, "not_found"},
		{"mount revoked machine", "POST", "/branches/b-1/environment/mounts", `{"machine_id":"m-old"}`, false, 409, "machine_revoked"},
		{"mount bad body", "POST", "/branches/b-1/environment/mounts", `{`, false, 400, "bad_request"},
		{"mount no machine", "POST", "/branches/b-1/environment/mounts", `{}`, false, 400, "bad_request"},
		{"focus unmounted", "PUT", "/branches/b-1/environment/focus", `{"kind":"machine","machine_id":"m-2"}`, false, 409, "mount_not_active"},
		{"focus unknown kind", "PUT", "/branches/b-1/environment/focus", `{"kind":"unknown"}`, false, 400, "bad_request"},
		{"focus none with machine", "PUT", "/branches/b-1/environment/focus", `{"kind":"none","machine_id":"m-1"}`, false, 400, "bad_request"},
		{"detach unmounted", "DELETE", "/branches/b-1/environment/mounts/m-2", "", false, 409, "mount_not_active"},
		{"detach foreign branch", "DELETE", "/branches/b-2/environment/mounts/m-1", "", false, 404, "not_found"},
		{"clear mounts foreign branch", "DELETE", "/branches/b-2/environment/mounts", "", false, 404, "not_found"},
		{"clear mounts missing branch", "DELETE", "/branches/b-9/environment/mounts", "", false, 404, "not_found"},
		{"clear mounts signed out", "DELETE", "/branches/b-1/environment/mounts", "", true, 401, "unauthorized"},
		{"default signed out", "GET", "/environment/default", "", true, 401, "unauthorized"},
		{"set default missing field", "PUT", "/environment/default", `{}`, false, 400, "bad_request"},
		{"set default unknown field", "PUT", "/environment/default", `{"machine_id":"m-2","extra":1}`, false, 400, "bad_request"},
		{"set default bad id", "PUT", "/environment/default", `{"machine_id":"bad id"}`, false, 400, "bad_request"},
		{"set default foreign machine", "PUT", "/environment/default", `{"machine_id":"m-x"}`, false, 404, "not_found"},
		{"set default revoked machine", "PUT", "/environment/default", `{"machine_id":"m-old"}`, false, 404, "not_found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, h := fixture(t)
			w := call(h, c.method, c.path, c.body, !c.signedOut)
			var e struct{ Error, Message string }
			_ = json.Unmarshal(w.Body.Bytes(), &e)
			if w.Code != c.status || e.Error != c.code {
				t.Fatalf("got %d %q, want %d %q: %s", w.Code, e.Error, c.status, c.code, w.Body)
			}
			if c.status == 404 && e.Message != "branch or machine not found" {
				t.Fatalf("404 message leaks detail: %q", e.Message)
			}
		})
	}
}

func TestCommands(t *testing.T) {
	b, h := fixture(t)
	snap := func() domain.BranchEnvSnapshot { return b.rows["b-1"].s }
	for _, s := range []struct {
		name, method, path, body string
		check                    func(domain.BranchEnvSnapshot) bool
	}{
		{"mount m-2 appends alongside m-1, focus kept", "POST", "/branches/b-1/environment/mounts", `{"machine_id":"m-2"}`,
			func(s domain.BranchEnvSnapshot) bool { return mountsSet(s, "m-1", "m-2") && s.Focus.Machine == "m-1" }},
		{"mount m-2 again is a no-op", "POST", "/branches/b-1/environment/mounts", `{"machine_id":"m-2"}`,
			func(s domain.BranchEnvSnapshot) bool { return mountsSet(s, "m-1", "m-2") }},
		{"focus m-2", "PUT", "/branches/b-1/environment/focus", `{"kind":"machine","machine_id":"m-2"}`,
			func(s domain.BranchEnvSnapshot) bool { return s.Focus.Machine == "m-2" }},
		{"detach focused m-2 falls back to remaining mount m-1", "DELETE", "/branches/b-1/environment/mounts/m-2", "",
			func(s domain.BranchEnvSnapshot) bool { return mountsOnly(s, "m-1") && s.Focus.Machine == "m-1" }},
		{"detach last mount m-1 keeps focus on sandboxless deployment", "DELETE", "/branches/b-1/environment/mounts/m-1", "",
			func(s domain.BranchEnvSnapshot) bool { return len(s.Mounts) == 0 && s.Focus.Machine == "m-1" }},
		{"mount m-1", "POST", "/branches/b-1/environment/mounts", `{"machine_id":"m-1"}`,
			func(s domain.BranchEnvSnapshot) bool { return mountsOnly(s, "m-1") }},
		{"focus m-1", "PUT", "/branches/b-1/environment/focus", `{"kind":"machine","machine_id":"m-1"}`,
			func(s domain.BranchEnvSnapshot) bool { return s.Focus.Machine == "m-1" }},
		{"clear focus", "PUT", "/branches/b-1/environment/focus", `{"kind":"none"}`,
			func(s domain.BranchEnvSnapshot) bool { return s.Focus.None() && mountsOnly(s, "m-1") }},
	} {
		w := call(h, s.method, s.path, s.body, true)
		if w.Code != http.StatusNoContent {
			t.Fatalf("%s: status %d: %s", s.name, w.Code, w.Body)
		}
		if !s.check(snap()) {
			t.Fatalf("%s: branch env %+v", s.name, snap())
		}
	}
	if b.rows["b-2"].ver != 1 {
		t.Fatalf("another owner's branch was written")
	}
}

// mountsOnly reports whether m is the branch's one mount.
func mountsOnly(s domain.BranchEnvSnapshot, m kernel.MachineID) bool {
	return len(s.Mounts) == 1 && s.Mounts[0].Machine == m
}

func mountsSet(s domain.BranchEnvSnapshot, want ...kernel.MachineID) bool {
	if len(s.Mounts) != len(want) {
		return false
	}
	for i, w := range want {
		if s.Mounts[i].Machine != w {
			return false
		}
	}
	return true
}

func TestDefaultMachine(t *testing.T) {
	_, h := fixture(t)
	check := func(want string) {
		t.Helper()
		w := call(h, "GET", "/environment/default", "", true)
		if w.Code != http.StatusOK {
			t.Fatalf("GET default: %d %s", w.Code, w.Body)
		}
		var got struct {
			Machine string `json:"machine_id"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Machine != want {
			t.Fatalf("GET default = %q (%v); want %q", got.Machine, err, want)
		}
	}
	check("")
	if w := call(h, "PUT", "/environment/default", `{"machine_id":"  m-2  "}`, true); w.Code != http.StatusNoContent {
		t.Fatalf("PUT trimmed m-2: %d %s", w.Code, w.Body)
	}
	check("m-2")
	if w := call(h, "PUT", "/environment/default", `{"machine_id":"   "}`, true); w.Code != http.StatusNoContent {
		t.Fatalf("PUT whitespace empty: %d %s", w.Code, w.Body)
	}
	check("")
}

func TestClearMountsIdempotent(t *testing.T) {
	b, h := fixture(t)
	if w := call(h, "DELETE", "/branches/b-1/environment/mounts", "", true); w.Code != http.StatusNoContent {
		t.Fatalf("first clear: %d %s", w.Code, w.Body)
	}
	if s := b.rows["b-1"].s; len(s.Mounts) != 0 || s.Focus.Machine != "m-1" {
		t.Fatalf("after clear = %+v; want empty mounts and focus kept", s)
	}
	ver := b.rows["b-1"].ver
	if w := call(h, "DELETE", "/branches/b-1/environment/mounts", "", true); w.Code != http.StatusNoContent {
		t.Fatalf("second clear: %d %s", w.Code, w.Body)
	}
	if b.rows["b-1"].ver != ver {
		t.Fatalf("idempotent clear wrote row: %d -> %d", ver, b.rows["b-1"].ver)
	}
}

func TestGetBranchEnvHidesRevokedMount(t *testing.T) {
	b, repos := newRepos()
	mine := domain.NewBranchEnv("b-1", me, "t-1")
	if _, err := mine.AttachApproved(domain.MachineInfo{Machine: "m-1", Owner: me}, t0); err != nil {
		t.Fatal(err)
	}
	b.rows["b-1"] = row{s: mine.Snapshot(), ver: 1}
	ms := machines{"m-1": {Machine: "m-1", Owner: me, Revoked: true}}
	h := http.NewServeMux()
	httpapi.Register(h, httpapi.UseCases{
		GetBranchEnv: app.NewGetBranchEnv(repos, allowAll, ms),
		NotFound:     errNotFound,
	})
	w := call(h, "GET", "/branches/b-1/environment", "", true)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}
	if !strings.Contains(w.Body.String(), `"mounts":[]`) {
		t.Fatalf("revoked mount leaked: %s", w.Body)
	}
}
