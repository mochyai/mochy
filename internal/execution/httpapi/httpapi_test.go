package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/execution/httpapi"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

var errBoom = errors.New("boom")

type fakeTx struct{ store.TxSeal }

func (fakeTx) OnCommit(func())       {}
func (fakeTx) Done() <-chan struct{} { return nil }

type fakeTail struct{ app.Tail }

type fake struct {
	app.ExecutionRepo
	app.EarlyStopRepo
	app.Leases
	app.StreamBatcher
	app.Work
	execs  map[kernel.ExecID]domain.Snapshot
	events []domain.CancelRequested
	early  map[kernel.ExecID]domain.CancelReason
}

func (f *fake) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, _ ...store.TxOption) error {
	return fn(ctx, fakeTx{})
}

func (f *fake) Hold(ctx context.Context, _ string) (context.Context, func()) { return ctx, func() {} }
func (f *fake) Subscribe(context.Context, ...string) <-chan store.Hint       { return nil }

func (f *fake) bind(store.Tx) app.Unit { return fakeUnit{f} }

type fakeUnit struct{ f *fake }

func (u fakeUnit) Executions() app.ExecutionRepo { return u.f }
func (u fakeUnit) EarlyStops() app.EarlyStopRepo { return u.f }
func (u fakeUnit) Stream() app.StreamLog         { return nil }
func (u fakeUnit) Purges() app.PurgeStore        { return nil }
func (u fakeUnit) Runs() app.RunRepo             { return nil }
func (u fakeUnit) Tx() store.Tx                  { return fakeTx{} }
func (u fakeUnit) OnCommit(fn func())            { fn() }

func (f *fake) LockRoots(context.Context, []kernel.ExecID) error { return nil }

func (f *fake) Get(_ context.Context, id kernel.ExecID) (*domain.Execution, app.Version, error) {
	if id == "broken" {
		return nil, 0, errBoom
	}
	sn, ok := f.execs[id]
	if !ok {
		return nil, 0, app.ErrNotFound
	}
	e, err := domain.Restore(sn)
	return e, 1, err
}

func (f *fake) Save(_ context.Context, e *domain.Execution, _ app.Version, evs ...domain.Event) error {
	f.execs[e.ID()] = e.Snapshot()
	for _, ev := range evs {
		if c, ok := ev.(domain.CancelRequested); ok {
			f.events = append(f.events, c)
		}
	}
	return nil
}

func (f *fake) Descendants(_ context.Context, root kernel.ExecID) ([]domain.EdgeRow, error) {
	if root != "t1" {
		return nil, nil
	}
	return []domain.EdgeRow{
		{Root: "t1", Parent: "t1", Child: "t2", Owner: "o1", Branch: "b1", RootRun: "r1",
			Delivery: domain.Background, State: domain.StateLive, HasWork: true},
	}, nil
}

func (f *fake) Record(_ context.Context, _ kernel.OwnerID, id kernel.ExecID, r domain.CancelReason) (bool, error) {
	if _, ok := f.execs[id]; ok {
		return true, nil
	}
	f.early[id] = r
	return false, nil
}

// call runs one request as owner ("" for none) and returns the raw body.
func call(t *testing.T, h http.Handler, owner kernel.OwnerID, method, path string) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	if owner != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner}))
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	var v any
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		t.Fatalf("%s %s: body %q is not JSON: %v", method, path, rec.Body.String(), err)
	}
	return rec.Code, rec.Body.String()
}

func TestRoutes(t *testing.T) {
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	f := &fake{
		execs: map[kernel.ExecID]domain.Snapshot{
			"t1": {ID: "t1", Kind: domain.KindTool, Root: "t1",
				Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
				FenceKey:  "exec:t1", Delivery: domain.Foreground, State: domain.StateLive, StartedAt: t0},
		},
		early: map[kernel.ExecID]domain.CancelReason{},
	}
	svc, err := app.New(app.Deps{
		Tx: f, Bind: f.bind, Leases: f, Holds: f, Batcher: f, Tail: fakeTail{}, Hints: f, Work: f,
		Clock: logicalclock.New(t0),
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	httpapi.Register(mux, svc)
	logs := testkit.CaptureLogs(t)
	cases := []struct {
		name, owner, method, path string
		code                      int
		body                      string
	}{
		{"status", "o1", "GET", "/executions/t1", 200,
			`{"id":"t1","kind":"tool","root":"t1","branch":"b1","root_run":"r1","delivery":"foreground","state":"live"}`},
		{"another owner", "o2", "GET", "/executions/t1", 404, `{"error":"not_found","message":"execution: not found"}`},
		{"no principal", "", "GET", "/executions/t1", 401, `{"error":"unauthorized","message":"unauthenticated"}`},
		{"bad id", "o1", "GET", "/executions/a%20b", 400, ""},
		{"internal error", "o1", "GET", "/executions/broken", 500, `{"error":"internal_error","message":"Internal Server Error"}`},
		{"lineage", "o1", "GET", "/executions/t1/lineage", 200,
			`{"root":"t1","edges":[{"child":"t1","branch":"b1","root_run":"r1","delivery":"foreground","state":"live","has_work":false},` +
				`{"parent":"t1","child":"t2","branch":"b1","root_run":"r1","delivery":"background","state":"live","has_work":true}]}`},
		{"lineage of another owner", "o2", "GET", "/executions/t1/lineage", 404, ""},
		{"cancel", "o1", "POST", "/executions/t1/cancel", 200, `{"early":false,"state":"stopping"}`},
		{"cancel of another owner", "o2", "POST", "/executions/t1/cancel", 404, ""},
		{"early cancel", "o1", "POST", "/executions/later/cancel", 200, `{"early":true}`},
		{"cancel by GET", "o1", "GET", "/executions/t1/cancel", 405, ""},
	}
	for _, c := range cases {
		if c.code == 405 {
			req := httptest.NewRequest(c.method, c.path, nil)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != c.code {
				t.Errorf("%s: %d, want %d", c.name, rec.Code, c.code)
			}
			continue
		}
		before := len(logs.String())
		code, body := call(t, mux, kernel.OwnerID(c.owner), c.method, c.path)
		if code != c.code || (c.body != "" && body != c.body+"\n") {
			t.Errorf("%s: %d %s, want %d %s", c.name, code, body, c.code, c.body)
		}
		// Only a 500 logs, once, with its path and the cause its body hides.
		logged := logs.String()[before:]
		if c.code == 500 && (strings.Count(logged, "\n") != 1 || !strings.Contains(logged, "execution/httpapi") ||
			!strings.Contains(logged, c.path) || !strings.Contains(logged, errBoom.Error())) {
			t.Errorf("%s: log %q, want one line with the path and the cause", c.name, logged)
		}
		if c.code != 500 && logged != "" {
			t.Errorf("%s: a %d was logged: %s", c.name, c.code, logged)
		}
	}
	if len(f.events) == 0 || f.events[0].Reason != domain.UserStop {
		t.Errorf("cancel events %+v: want reason user_stop", f.events)
	}

	// Once ended, status and cancel show the terminal outcome.
	sn := f.execs["t1"]
	sn.State = domain.StateDelivered
	sn.Route = domain.ToNone
	sn.Outcome = domain.Outcome{Status: domain.Cancelled, Reason: "user_stop"}
	sn.EndedAt = t0
	f.execs["t1"] = sn
	_, body := call(t, mux, "o1", "GET", "/executions/t1")
	want := `{"id":"t1","kind":"tool","root":"t1","branch":"b1","root_run":"r1","delivery":"foreground","state":"delivered",` +
		`"outcome":{"status":"cancelled","reason":"user_stop"},"ended_at":"2026-10-30T12:00:00Z"}` + "\n"
	if body != want {
		t.Errorf("ended status %s, want %s", body, want)
	}
	_, body = call(t, mux, "o1", "POST", "/executions/t1/cancel")
	if body != `{"early":false,"state":"delivered","outcome":{"status":"cancelled","reason":"user_stop"}}`+"\n" {
		t.Errorf("cancel after end %s", body)
	}
}
