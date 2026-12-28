package httpapi_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/monitor/app"
	monitordata "github.com/mochyai/mochy/internal/monitor/data"
	"github.com/mochyai/mochy/internal/monitor/domain"
	"github.com/mochyai/mochy/internal/monitor/httpapi"
	monitorworker "github.com/mochyai/mochy/internal/monitor/worker"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
)

func TestMain(m *testing.M) { os.Exit(matrix.Main(m)) }

var start = time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)

// fx is the monitor routes over the monitor service on real stores. Owner
// o1's conversation is tree t1 (branch b1) with a sub-agent in tree ts
// (branch bs); t2 (branch b2) is another conversation of o1.
type fx struct {
	t     *testing.T
	db    store.DB
	clock *logicalclock.Clock
	conv  *convapp.Service
	svc   *app.Service
	mux   *http.ServeMux
	lease kernel.LeaseRef
}

// roots puts the sub-agent bs under b1; every other branch is its own
// conversation.
type roots struct{}

func (roots) Root(_ context.Context, b kernel.BranchID, tree kernel.TreeID) (kernel.BranchID, kernel.TreeID, error) {
	if b == "bs" {
		return "b1", "t1", nil
	}
	return b, tree, nil
}

func both(t *testing.T, fn func(t *testing.T, f *fx)) {
	t.Parallel()
	migs := []store.Migrations{workdata.Migrations(), conversationdata.Migrations(), activitydata.Migrations(), monitordata.Migrations()}
	matrix.Run(t, migs, func(t *testing.T, db store.DB) {
		reg := workapp.NewRegistry()
		clock := logicalclock.New(start)
		conv := conversationdata.New(db, wire.NewRegistry())
		f := &fx{t: t, db: db, clock: clock, conv: convapp.NewService(conv.Bind, conv), mux: http.NewServeMux()}
		f.svc = app.New(app.Deps{DB: db, Bind: monitordata.Bind, ReadBind: monitordata.ReadBind, Work: workapp.NewQueue(workdata.New(db, workdata.Options{Kinds: reg.Spec}), clock),
			Conv: f.conv, Activity: activitydata.New(db).Bind, Roots: roots{}, Clock: clock})
		for _, k := range monitorworker.Kinds(f.svc, f.clock) {
			if err := reg.Register(k); err != nil {
				t.Fatal(err)
			}
		}
		httpapi.Register(f.mux, f.svc)
		f.lease = f.acquire("call-lease")
		for _, c := range []struct {
			o  kernel.OwnerID
			tr kernel.TreeID
			b  kernel.BranchID
		}{{"o1", "t1", "b1"}, {"o1", "ts", "bs"}, {"o1", "t2", "b2"}} {
			f.open(c.o, c.tr, c.b)
		}
		fn(t, f)
	})
}

func (f *fx) open(o kernel.OwnerID, tr kernel.TreeID, b kernel.BranchID) {
	f.t.Helper()
	act := actapp.Binder(activitydata.New(f.db).Bind)
	err := f.db.InTx(f.t.Context(), func(ctx context.Context, tx store.Tx) error {
		l := act.Begin(tx)
		if err := convapp.NewOpenRoot().Do(ctx, f.conv.Bind(tx, convapp.Listed{List: l, Clock: f.clock}), o, tr, b, f.clock.Now()); err != nil {
			return err
		}
		return l.Flush(ctx)
	})
	if err != nil {
		f.t.Fatal(err)
	}
}

// acquire takes the lease key for the rest of the test.
func (f *fx) acquire(key string) kernel.LeaseRef {
	f.t.Helper()
	held, done := f.db.Process().Hold(f.t.Context(), key)
	f.t.Cleanup(done)
	var lease kernel.LeaseRef
	err := f.db.InTx(held, func(_ context.Context, tx store.Tx) (err error) {
		lease, err = f.db.Leases().Acquire(tx, key)
		return err
	})
	if err != nil {
		f.t.Fatal(err)
	}
	return lease
}

// create makes a monitor of o1 on branch b of tree tr every ten minutes.
func (f *fx) create(tr kernel.TreeID, b kernel.BranchID, desc string) domain.Monitor {
	f.t.Helper()
	every := int64(10 * time.Minute / time.Millisecond)
	m, err := f.svc.Create(f.t.Context(), app.CreateInput{Owner: "o1", Branch: b, Tree: tr, Exec: kernel.ExecID("x" + desc),
		Lease: f.lease, Request: domain.Request{Description: desc, Prompt: "look", IntervalMS: &every}})
	if err != nil {
		f.t.Fatal(err)
	}
	return m
}

// serve answers method path for owner o; an empty o is no principal.
func (f *fx) serve(o kernel.OwnerID, method, path string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	if o != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: o, Subject: string(o)}))
	}
	rec := httptest.NewRecorder()
	f.mux.ServeHTTP(rec, req)
	return rec
}

type listBody struct {
	Monitors []map[string]any `json:"monitors"`
}

func (f *fx) list(o kernel.OwnerID, tr string) []map[string]any {
	f.t.Helper()
	rec := f.serve(o, http.MethodGet, "/trees/"+tr+"/monitors")
	if rec.Code != http.StatusOK {
		f.t.Fatalf("GET monitors of %s = %d %s", tr, rec.Code, rec.Body)
	}
	var body listBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Monitors == nil {
		f.t.Fatalf("list body %s: %v", rec.Body, err)
	}
	return body.Monitors
}

// The panel lists the conversation's monitors, a sub-agent's included, as
// stored: the active ones, then the ended ones with why they ended. Another
// conversation's are not in it, and another owner sees none.
func TestListShowsTheConversationsMonitors(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		a := f.create("t1", "b1", "a")
		sub := f.create("ts", "bs", "sub")
		ended := f.create("t1", "b1", "ended")
		f.create("t2", "b2", "elsewhere")
		f.clock.AdvanceTo(start.Add(250 * time.Millisecond))
		err := f.db.InTx(t.Context(), func(_ context.Context, tx store.Tx) error {
			_, _, err := monitordata.Bind(tx).End(ended.ID, domain.EndExpired, f.clock.Now())
			return err
		})
		if err != nil {
			t.Fatal(err)
		}

		rec := f.serve("o1", http.MethodGet, "/trees/t1/monitors")
		if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("GET = %d %s", rec.Code, rec.Body)
		}
		got := map[string]string{}
		var body struct {
			Monitors []json.RawMessage `json:"monitors"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		for _, raw := range body.Monitors {
			var v struct {
				ID, Status string
			}
			if err := json.Unmarshal(raw, &v); err != nil {
				t.Fatal(err)
			}
			got[v.ID] = string(raw)
		}
		if len(body.Monitors) != 3 || !strings.Contains(got[string(ended.ID)], `"status":"expired"`) ||
			!strings.Contains(got[string(ended.ID)], `"ended_at":"2026-12-04T09:00:00.25Z"`) ||
			!strings.Contains(got[string(sub.ID)], `"branch":"bs"`) {
			t.Fatalf("monitors of t1: %s", rec.Body)
		}
		want := `{"id":"` + string(a.ID) + `","description":"a","prompt":"look","interval_ms":600000,"has_command":false,` +
			`"recurring":true,"status":"active","fires":0,"check_errors":0,"next_at":"2026-12-04T09:10:00Z",` +
			`"expires_at":"2026-12-11T09:00:00Z","created_at":"2026-12-04T09:00:00Z","branch":"b1"}`
		if got[string(a.ID)] != want {
			t.Fatalf("view of a = %s\nwant %s", got[string(a.ID)], want)
		}
		if ms := f.list("o1", "ts"); len(ms) != 0 {
			t.Fatalf("a sub-agent's own tree is not a conversation the panel lists: %v", ms)
		}
		if ms := f.list("o2", "t1"); len(ms) != 0 {
			t.Fatalf("another owner sees %v", ms)
		}
	})
}

// Cancel stops a monitor of the conversation, a sub-agent's included, and
// answers its view; again, it answers the same. Through another
// conversation, a sub-agent's own tree, another owner or an unknown id it
// is 404 and the monitor stays active.
func TestCancelStopsWithinTheConversation(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		a := f.create("t1", "b1", "a")
		sub := f.create("ts", "bs", "sub")
		for _, c := range []struct {
			o    kernel.OwnerID
			path string
		}{
			{"o1", "/trees/t2/monitors/" + string(a.ID) + "/cancel"},
			{"o1", "/trees/ts/monitors/" + string(sub.ID) + "/cancel"},
			{"o2", "/trees/t1/monitors/" + string(a.ID) + "/cancel"},
			{"o1", "/trees/t1/monitors/m00000000000000000000000000000000/cancel"},
		} {
			rec := f.serve(c.o, http.MethodPost, c.path)
			if rec.Code != http.StatusNotFound || strings.TrimSpace(rec.Body.String()) != `{"error":"not_found","message":"monitor not found"}` {
				t.Errorf("%s by %s = %d %s, want 404", c.path, c.o, rec.Code, rec.Body)
			}
		}
		for _, m := range f.list("o1", "t1") {
			if m["status"] != "active" {
				t.Fatalf("a refused cancel changed %v", m)
			}
		}
		for _, m := range []domain.Monitor{a, sub, a} {
			rec := f.serve("o1", http.MethodPost, "/trees/t1/monitors/"+string(m.ID)+"/cancel")
			var v domain.View
			if err := json.Unmarshal(rec.Body.Bytes(), &v); rec.Code != http.StatusOK || err != nil {
				t.Fatalf("cancel %s = %d %s", m.ID, rec.Code, rec.Body)
			}
			if v.ID != string(m.ID) || v.Status != "cancelled" || v.EndedAt != "2026-12-04T09:00:00Z" {
				t.Fatalf("cancelled view %+v", v)
			}
		}
	})
}

func TestRoutesNeedAPrincipalAndATreeID(t *testing.T) {
	both(t, func(t *testing.T, f *fx) {
		for _, c := range []struct {
			o            kernel.OwnerID
			method, path string
			code         int
		}{
			{"", http.MethodGet, "/trees/t1/monitors", http.StatusUnauthorized},
			{"", http.MethodPost, "/trees/t1/monitors/m1/cancel", http.StatusUnauthorized},
			{"o1", http.MethodGet, "/trees/a:b/monitors", http.StatusBadRequest},
			{"o1", http.MethodPost, "/trees/a:b/monitors/m1/cancel", http.StatusBadRequest},
		} {
			if rec := f.serve(c.o, c.method, c.path); rec.Code != c.code {
				t.Errorf("%s %s = %d %s, want %d", c.method, c.path, rec.Code, rec.Body, c.code)
			}
		}
	})
}
