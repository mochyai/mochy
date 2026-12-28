package httpapi_test

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/activity/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

func fixture() (*mem, http.Handler) {
	m := newMem()
	m.project(domain.BranchForked{Branch: "b1", Owner: "alice", Tree: "t1", Origin: domain.OriginUser, At: t0},
		domain.MessageCommitted{Branch: "b1", Head: 1, At: t0, Nodes: []wire.CommittedNode{{No: 1, Role: "user", Visible: true, Preview: "hi"}}},
		domain.TitleSet{Branch: "b1", Title: "Deploy"},
		domain.RunStarted{Branch: "b1", Run: "r1", ClientRun: "c1"},
		domain.RunEnded{Branch: "b1", Run: "r1", Outcome: domain.OutcomeCompleted})
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{GetList: app.NewGetList(m), Search: app.NewSearch(m),
		MarkRead: app.NewMarkRead(m, m.Bind), MarkUnread: app.NewMarkUnread(m, m.Bind), AckRuns: app.NewAckRuns(m, m.Bind)})
	return m, mux
}

func serve(h http.Handler, method, path, body string, p *kernel.Principal) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if p != nil {
		r = r.WithContext(identity.WithPrincipal(r.Context(), *p))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

var (
	alice = &kernel.Principal{Owner: "alice"}
	bob   = &kernel.Principal{Owner: "bob"}
)

// The read marks decode their bodies strictly and call no use case on a bad
// one; not found is 404 (code:conversation#23, on the new routes).
func TestMarks(t *testing.T) {
	cases := []struct {
		name, method, path, body string
		p                        *kernel.Principal
		status                   int
		called                   bool
	}{
		{"read", "POST", "/activity/branches/b1/read", `{"up_to":1}`, alice, 204, true},
		{"read missing up_to", "POST", "/activity/branches/b1/read", `{}`, alice, 400, false},
		{"read null up_to", "POST", "/activity/branches/b1/read", `{"up_to":null}`, alice, 400, false},
		{"read string up_to", "POST", "/activity/branches/b1/read", `{"up_to":"1"}`, alice, 400, false},
		{"read negative", "POST", "/activity/branches/b1/read", `{"up_to":-1}`, alice, 400, false},
		{"read unknown field", "POST", "/activity/branches/b1/read", `{"up_to":1,"read":true}`, alice, 400, false},
		{"read trailing data", "POST", "/activity/branches/b1/read", `{"up_to":1}{}`, alice, 400, false},
		{"read other owner", "POST", "/activity/branches/b1/read", `{"up_to":1}`, bob, 404, true},
		{"read missing branch", "POST", "/activity/branches/nope/read", `{"up_to":1}`, alice, 404, true},
		{"read unauthenticated", "POST", "/activity/branches/b1/read", `{"up_to":1}`, nil, 401, false},
		{"unread", "POST", "/activity/branches/b1/unread", ``, alice, 204, true},
		{"ack", "POST", "/activity/trees/t1/ack", `{"runs":["c1"]}`, alice, 204, true},
		{"ack empty", "POST", "/activity/trees/t1/ack", `{"runs":[]}`, alice, 400, false},
		{"ack not a list", "POST", "/activity/trees/t1/ack", `{"runs":"c1"}`, alice, 400, false},
		{"ack other tree", "POST", "/activity/trees/t9/ack", `{"runs":["c1"]}`, alice, 404, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m, h := fixture()
			w := serve(h, c.method, c.path, c.body, c.p)
			if w.Code != c.status || (m.txs > 0) != c.called {
				t.Fatalf("status %d (%s), use case called %v; want %d, %v", w.Code, w.Body, m.txs > 0, c.status, c.called)
			}
		})
	}
}

// The list is every tree whole at its version; after an ack of the client
// run id the entry is read and its tree one version on.
func TestListAfterMarks(t *testing.T) {
	_, h := fixture()
	list := func() app.TreesJSON {
		t.Helper()
		w := serve(h, "GET", "/activity/list", "", alice)
		var out app.TreesJSON
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("list %d %s", w.Code, w.Body)
		}
		return out
	}
	snap := list()
	b := snap.Trees["t1"].Branches[0]
	if !b.HasUnread || b.LatestRun.RunID != "c1" || b.ReadUpTo != 1 || b.Title != "Deploy" {
		t.Fatalf("snapshot %+v", snap)
	}
	if w := serve(h, "POST", "/activity/trees/t1/ack", `{"runs":["c1"]}`, alice); w.Code != 204 {
		t.Fatalf("ack %d", w.Code)
	}
	after := list()
	if got := after.Trees["t1"]; got.Branches[0].HasUnread || got.Version != snap.Trees["t1"].Version+1 {
		t.Fatalf("after ack %+v", after)
	}
	w := serve(h, "GET", "/activity/search?q=dep", "", alice)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"branch_id":"b1"`) {
		t.Fatalf("search %d %s", w.Code, w.Body)
	}
	if w := serve(h, "GET", "/activity/search?q=", "", alice); w.Code != 400 {
		t.Fatalf("empty search %d", w.Code)
	}
}

func TestListPaginatedAndSingleTree(t *testing.T) {
	m := newMem()
	for _, seed := range []struct {
		tree   kernel.TreeID
		branch kernel.BranchID
		at     time.Time
		pinned bool
	}{
		{"t1", "b1", t0.Add(1 * time.Second), false},
		{"t2", "b2", t0.Add(2 * time.Second), false},
		{"t3", "b3", t0.Add(3 * time.Second), false},
		{"t4", "b4", t0.Add(1 * time.Second), true}, // pinned sorts first
	} {
		fs := []domain.Fact{
			domain.BranchForked{Branch: seed.branch, Owner: "alice", Tree: seed.tree, Origin: domain.OriginUser, At: seed.at},
			domain.MessageCommitted{Branch: seed.branch, Head: 1, At: seed.at, Nodes: []wire.CommittedNode{{No: 1, Role: "user", Visible: true, Preview: "hi"}}},
		}
		if seed.pinned {
			fs = append(fs, domain.PinSet{Branch: seed.branch, Pinned: true})
		}
		m.project(fs...)
	}
	mux := http.NewServeMux()
	httpapi.Register(mux, httpapi.UseCases{GetList: app.NewGetList(m), Search: app.NewSearch(m),
		MarkRead: app.NewMarkRead(m, m.Bind), MarkUnread: app.NewMarkUnread(m, m.Bind), AckRuns: app.NewAckRuns(m, m.Bind)})

	// Unpaged (no params): all 4 trees, no next_cursor.
	wFull := serve(mux, "GET", "/activity/list", "", alice)
	var full app.TreesJSON
	if wFull.Code != 200 || json.Unmarshal(wFull.Body.Bytes(), &full) != nil || len(full.Trees) != 4 || full.NextCursor != "" {
		t.Fatalf("full list = %d %s", wFull.Code, wFull.Body)
	}

	// Paginated with limit=2: page 1 has {t4, t3} + next_cursor; page 2 has {t2, t1} and no next_cursor.
	w1 := serve(mux, "GET", "/activity/list?limit=2", "", alice)
	var p1 app.TreesJSON
	if w1.Code != 200 || json.Unmarshal(w1.Body.Bytes(), &p1) != nil {
		t.Fatalf("page 1 = %d %s", w1.Code, w1.Body)
	}
	if len(p1.Trees) != 2 || p1.Trees["t4"].Version == 0 || p1.Trees["t3"].Version == 0 || p1.NextCursor == "" {
		t.Fatalf("page 1 unexpected: %+v", p1)
	}
	w2 := serve(mux, "GET", "/activity/list?limit=2&after="+p1.NextCursor, "", alice)
	var p2 app.TreesJSON
	if w2.Code != 200 || json.Unmarshal(w2.Body.Bytes(), &p2) != nil {
		t.Fatalf("page 2 = %d %s", w2.Code, w2.Body)
	}
	if len(p2.Trees) != 2 || p2.Trees["t2"].Version == 0 || p2.Trees["t1"].Version == 0 || p2.NextCursor != "" {
		t.Fatalf("page 2 unexpected: %+v", p2)
	}
	// A next_cursor an earlier server minted, built here from its JSON, still
	// pages: servers of adjacent versions read each other's tokens.
	earlier := base64.RawURLEncoding.EncodeToString([]byte(`{"p":false,"a":"2026-10-30T12:00:03Z","t":"t3"}`))
	if earlier != p1.NextCursor {
		t.Fatalf("next_cursor = %q, an earlier server minted %q for the same place", p1.NextCursor, earlier)
	}
	wOld := serve(mux, "GET", "/activity/list?limit=2&after="+earlier, "", alice)
	var pOld app.TreesJSON
	if wOld.Code != 200 || json.Unmarshal(wOld.Body.Bytes(), &pOld) != nil || len(pOld.Trees) != 2 || pOld.Trees["t2"].Version == 0 {
		t.Fatalf("page after an earlier token = %d %s", wOld.Code, wOld.Body)
	}

	// Limit above 200 is capped, and ?after= without limit defaults to 50.
	if w := serve(mux, "GET", "/activity/list?limit=500", "", alice); w.Code != 200 {
		t.Fatalf("capped limit = %d %s", w.Code, w.Body)
	}
	if w := serve(mux, "GET", "/activity/list?after="+p1.NextCursor, "", alice); w.Code != 200 {
		t.Fatalf("after without limit = %d %s", w.Code, w.Body)
	}

	// Single-tree lookup (?tree=<id>): found, missing, and cross-owner.
	wTree := serve(mux, "GET", "/activity/list?tree=t2", "", alice)
	var single app.TreesJSON
	if wTree.Code != 200 || json.Unmarshal(wTree.Body.Bytes(), &single) != nil || len(single.Trees) != 1 || single.Trees["t2"].Version == 0 {
		t.Fatalf("single tree = %d %s", wTree.Code, wTree.Body)
	}
	for _, tc := range []struct {
		name string
		path string
		who  *kernel.Principal
	}{
		{"missing tree", "/activity/list?tree=nope", alice},
		{"other owner tree", "/activity/list?tree=t2", bob},
	} {
		w := serve(mux, "GET", tc.path, "", tc.who)
		var out app.TreesJSON
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil || len(out.Trees) != 0 {
			t.Fatalf("%s = %d %s, want empty trees", tc.name, w.Code, w.Body)
		}
	}

	// Malformed parameters return 400.
	for _, bad := range []string{
		"/activity/list?limit=0",
		"/activity/list?limit=-5",
		"/activity/list?limit=abc",
		"/activity/list?after=not-a-valid-cursor",
		"/activity/list?after=" + base64.RawURLEncoding.EncodeToString([]byte(`{"p":false,"a":"2026-10-30T12:00:03Z","t":"t3"}]`)),
		"/activity/list?tree=",
		"/activity/list?tree=t1&limit=10",
		"/activity/list?tree=t1&after=" + p1.NextCursor,
	} {
		if w := serve(mux, "GET", bad, "", alice); w.Code != 400 || !strings.Contains(w.Body.String(), `"error":"bad_request"`) {
			t.Errorf("%s = %d %s, want 400 bad_request", bad, w.Code, w.Body)
		}
	}
}
