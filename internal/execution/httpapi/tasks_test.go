package httpapi_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/execution/httpapi"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
)

type taskFake struct {
	fake
	trees           map[kernel.ExecID]kernel.TreeID
	streams         map[kernel.ExecID][]domain.Chunk
	streamErr       map[kernel.ExecID]error
	endOnStop       map[kernel.ExecID]bool
	wakes           map[string]chan struct{}
	headCalled      map[kernel.ExecID]int
	subStreamCalled int
	txCount         int
	readCount       int
}

func newTaskFake() *taskFake {
	return &taskFake{
		fake: fake{
			execs: map[kernel.ExecID]domain.Snapshot{},
			early: map[kernel.ExecID]domain.CancelReason{},
		},
		trees:      map[kernel.ExecID]kernel.TreeID{},
		streams:    map[kernel.ExecID][]domain.Chunk{},
		streamErr:  map[kernel.ExecID]error{},
		endOnStop:  map[kernel.ExecID]bool{},
		wakes:      map[string]chan struct{}{},
		headCalled: map[kernel.ExecID]int{},
	}
}

func (f *taskFake) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	f.txCount++
	return f.fake.InTx(ctx, fn, opts...)
}

func (f *taskFake) bind(store.Tx) app.Unit { return taskFakeUnit{f} }

type taskFakeUnit struct{ f *taskFake }

func (u taskFakeUnit) Executions() app.ExecutionRepo { return u.f }
func (u taskFakeUnit) EarlyStops() app.EarlyStopRepo { return u.f }
func (u taskFakeUnit) Stream() app.StreamLog         { return taskStream{f: u.f} }
func (u taskFakeUnit) Purges() app.PurgeStore        { return nil }
func (u taskFakeUnit) Runs() app.RunRepo             { return taskRuns{f: u.f} }
func (u taskFakeUnit) Tx() store.Tx                  { return fakeTx{} }
func (u taskFakeUnit) OnCommit(fn func())            { fn() }

type taskTail struct{ f *taskFake }

func (t taskTail) Subscribe(_ context.Context, keys ...string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 4)
	for _, k := range keys {
		t.f.wakes[k] = ch
	}
	return ch, func() {}
}

func (t taskTail) SubscribeStream(_ context.Context, _ kernel.ExecID) (<-chan struct{}, <-chan struct{}, func()) {
	t.f.subStreamCalled++
	return make(chan struct{}), nil, func() {}
}

func (t taskTail) ByIDsAt(context.Context, store.Snapshot, []kernel.ExecID) ([]*domain.Execution, error) {
	return nil, app.ErrInvalidDeps
}

func (f *taskFake) Save(_ context.Context, e *domain.Execution, _ app.Version, evs ...domain.Event) error {
	sn := e.Snapshot()
	if f.endOnStop[sn.ID] && sn.State == domain.StateStopping {
		sn.State = domain.StateDelivered
		sn.Route = domain.ToNone
		sn.Outcome = domain.Outcome{Status: domain.Cancelled, Reason: string(domain.UserStop)}
		sn.EndedAt = sn.CancelRequestedAt
	}
	f.execs[sn.ID] = sn
	for _, ev := range evs {
		if c, ok := ev.(domain.CancelRequested); ok {
			f.events = append(f.events, c)
		}
	}
	if ch, ok := f.wakes[app.ExecTopic(sn.ID)]; ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return nil
}

type taskRuns struct {
	app.RunRepo
	f *taskFake
}

func (r taskRuns) Tasks(_ context.Context, owner kernel.OwnerID, tree kernel.TreeID) ([]app.Task, error) {
	var out []app.Task
	for id, tr := range r.f.trees {
		if tr != tree {
			continue
		}
		sn, ok := r.f.execs[id]
		if !ok || sn.Placement.Owner != owner || sn.Delivery != domain.Background {
			continue
		}
		e, err := domain.Restore(sn)
		if err != nil {
			return nil, err
		}
		out = append(out, app.Task{Exec: e, Tree: tr})
	}
	return out, nil
}

func (r taskRuns) Task(_ context.Context, id kernel.ExecID) (app.Task, error) {
	sn, ok := r.f.execs[id]
	tr, hasTree := r.f.trees[id]
	if !ok || !hasTree {
		return app.Task{}, app.ErrNotFound
	}
	e, err := domain.Restore(sn)
	if err != nil {
		return app.Task{}, err
	}
	return app.Task{Exec: e, Tree: tr}, nil
}

// taskReader is the fake's committed reads, each a snapshot outside any Tx.
type taskReader struct {
	app.RunReader
	f *taskFake
}

func (r taskReader) ReadTasks(ctx context.Context, o kernel.OwnerID, tree kernel.TreeID, _ bool, fn func([]app.Task, []app.TaskAgent, app.StreamReads) error) error {
	r.f.readCount++
	ts, err := taskRuns{f: r.f}.Tasks(ctx, o, tree)
	if err != nil {
		return err
	}
	return fn(ts, nil, taskStream{f: r.f})
}

type taskStream struct {
	app.StreamLog
	f *taskFake
}

func (s taskStream) Head(ctx context.Context, id kernel.ExecID) (domain.StreamHead, error) {
	return s.PlanHead(ctx, id)
}

func (s taskStream) PlanHead(_ context.Context, id kernel.ExecID) (domain.StreamHead, error) {
	s.f.headCalled[id]++
	if err := s.f.streamErr[id]; err != nil {
		return domain.StreamHead{}, err
	}
	cs, ok := s.f.streams[id]
	if !ok {
		return domain.StreamHead{}, app.ErrNotFound
	}
	var ctrl []domain.Chunk
	for _, c := range cs {
		if c.Control() {
			ctrl = append(ctrl, c)
		}
	}
	var tail *domain.Chunk
	if len(cs) > 0 {
		last := cs[len(cs)-1]
		tail = &last
	}
	return domain.Fold(ctrl, tail), nil
}

func (s taskStream) ReadRange(_ context.Context, id kernel.ExecID, from int64, limit int) ([]domain.Chunk, error) {
	if err := s.f.streamErr[id]; err != nil {
		return nil, err
	}
	cs := s.f.streams[id]
	var out []domain.Chunk
	for _, c := range cs {
		if c.Seq >= from {
			out = append(out, c)
			if len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (f *taskFake) ForegroundTree(context.Context, kernel.ExecID) ([]app.TreeNode, error) {
	return nil, nil
}

type taskWork struct{}

func (taskWork) VoidTx(context.Context, store.Tx, workapp.ItemRef) error            { return nil }
func (taskWork) WakeTx(context.Context, store.Tx, workapp.ItemRef, time.Time) error { return nil }

func buildTasksMux(t *testing.T, f *taskFake, now time.Time) (*http.ServeMux, *app.Service) {
	t.Helper()
	svc, err := app.New(app.Deps{
		Tx: f, Bind: f.bind, Leases: f, Holds: f, Batcher: f, Tail: taskTail{f: f}, Hints: f, Work: taskWork{},
		Clock: logicalclock.New(now), ReadBatch: 2, Runs: taskReader{f: f},
	})
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	httpapi.Register(mux, svc)
	return mux, svc
}

func TestTaskRoutesListAndRounds(t *testing.T) {
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	f := newTaskFake()
	// Sub-agent background run: 2 ended rounds, round 3 open.
	f.execs["sub1"] = domain.Snapshot{
		ID: "sub1", Kind: domain.KindRun, Parent: "r1", Root: "r1",
		Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
		FenceKey:  "writer:b2", Work: "w1", Delivery: domain.Background, State: domain.StateLive,
		StartedAt: t0, Label: domain.Label{Tool: "Agent", Call: "call_sub1"},
	}
	f.trees["sub1"] = "tree1"
	f.streams["sub1"] = []domain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: domain.ChunkGenStart},
		{Seq: 2, Gen: 1, Round: 2, Kind: domain.ChunkRound},
		{Seq: 3, Gen: 1, Round: 2, Kind: domain.ChunkData, Payload: []byte(`{"type":"TEXT_MESSAGE_END","messageId":"m2"}`)},
		{Seq: 4, Gen: 1, Round: 3, Kind: domain.ChunkRound},
	}
	// Sub-agent whose round 2 just closed without round 3 mark yet.
	f.execs["sub2"] = domain.Snapshot{
		ID: "sub2", Kind: domain.KindRun, Parent: "r1", Root: "r1",
		Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
		FenceKey:  "writer:b3", Work: "w2", Delivery: domain.Background, State: domain.StateLive,
		StartedAt: t0, Label: domain.Label{Tool: "Agent", Call: "call_sub2"},
	}
	f.trees["sub2"] = "tree1"
	f.streams["sub2"] = []domain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: domain.ChunkGenStart},
		{Seq: 2, Gen: 1, Round: 2, Kind: domain.ChunkRound},
		{Seq: 3, Gen: 1, Round: 2, Kind: domain.ChunkData, Payload: []byte(`{"type":"TOOL_CALL_END","toolCallId":"tc1"}`)},
	}
	// Sub-agent with purged stream: rounds omitted, no error.
	f.execs["sub3"] = domain.Snapshot{
		ID: "sub3", Kind: domain.KindRun, Parent: "r1", Root: "r1",
		Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
		FenceKey:  "writer:b4", Work: "w3", Delivery: domain.Background, State: domain.StateDelivered,
		Route: domain.ToNone, Outcome: domain.Outcome{Status: domain.Failed, Reason: "boom"},
		StartedAt: t0, EndedAt: t0.Add(time.Minute), Label: domain.Label{Tool: "Agent", Call: "call_sub3"},
	}
	f.trees["sub3"] = "tree1"
	// Background tool task (KindTool): Head is never called, rounds omitted.
	f.execs["cmd1"] = domain.Snapshot{
		ID: "cmd1", Kind: domain.KindTool, Parent: "r1", Root: "r1",
		Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
		FenceKey:  "exec:cmd1", Work: "w4", Delivery: domain.Background, State: domain.StateLive,
		StartedAt: t0, Label: domain.Label{Tool: "exec_command", Call: "call_cmd1"},
	}
	f.trees["cmd1"] = "tree1"

	mux, _ := buildTasksMux(t, f, t0)

	// Unauthenticated and bad tree id.
	if code, _ := call(t, mux, "", "GET", "/trees/tree1/tasks"); code != 401 {
		t.Fatalf("unauth = %d, want 401", code)
	}
	if code, _ := call(t, mux, "o1", "GET", "/trees/a%20b/tasks"); code != 400 {
		t.Fatalf("bad tree = %d, want 400", code)
	}
	// Empty tree or foreign owner returns empty array, not null.
	code, body := call(t, mux, "o2", "GET", "/trees/tree1/tasks")
	if code != 200 || body != "{\"tasks\":[]}\n" {
		t.Fatalf("foreign tree = %d %s", code, body)
	}

	// The listing, round counting included, only reads: one snapshot and
	// no write transaction.
	f.txCount, f.readCount = 0, 0
	code, body = call(t, mux, "o1", "GET", "/trees/tree1/tasks")
	if code != 200 {
		t.Fatalf("list = %d %s", code, body)
	}
	if f.txCount != 0 || f.readCount != 1 {
		t.Fatalf("list used %d transactions and %d reads, want none and 1", f.txCount, f.readCount)
	}
	if f.subStreamCalled != 0 {
		t.Fatalf("SubscribeStream called %d times, want 0", f.subStreamCalled)
	}
	var got struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	byID := map[string]map[string]any{}
	for _, tk := range got.Tasks {
		byID[tk["id"].(string)] = tk
	}
	if len(byID) != 4 {
		t.Fatalf("got %d tasks: %s", len(byID), body)
	}
	if byID["sub1"]["rounds"] != float64(2) || byID["sub1"]["session_id"] != "b1" ||
		byID["sub1"]["call_id"] != "call_sub1" || byID["sub1"]["tool"] != "Agent" || byID["sub1"]["status"] != "running" {
		t.Fatalf("sub1 = %v", byID["sub1"])
	}
	if byID["sub2"]["rounds"] != float64(2) {
		t.Fatalf("sub2 = %v", byID["sub2"])
	}
	if _, has := byID["sub3"]["rounds"]; has || byID["sub3"]["failure_reason"] != "boom" || byID["sub3"]["status"] != "failed" {
		t.Fatalf("sub3 = %v", byID["sub3"])
	}
	if _, has := byID["cmd1"]["rounds"]; has || f.headCalled["cmd1"] != 0 {
		t.Fatalf("cmd1 should not read stream: task=%v headCalls=%d", byID["cmd1"], f.headCalled["cmd1"])
	}

	// Stream read failure surfaces 500 and logs its cause.
	logs := testkit.CaptureLogs(t)
	f.streamErr["sub1"] = errors.New("db down")
	if code, body := call(t, mux, "o1", "GET", "/trees/tree1/tasks"); code != 500 || strings.Contains(body, "db down") {
		t.Fatalf("stream error = %d %s, want a bare 500", code, body)
	}
	if got := logs.String(); !strings.Contains(got, "/trees/tree1/tasks") || !strings.Contains(got, "db down") {
		t.Fatalf("log = %q, want the path and the cause", got)
	}
}

func TestTaskCancelRoute(t *testing.T) {
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	f := newTaskFake()
	f.execs["sub1"] = domain.Snapshot{
		ID: "sub1", Kind: domain.KindRun, Parent: "r1", Root: "r1",
		Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
		FenceKey:  "writer:b2", Work: "w1", Delivery: domain.Background, State: domain.StateLive,
		StartedAt: t0, Label: domain.Label{Tool: "Agent", Call: "call_sub1"},
	}
	f.trees["sub1"] = "tree1"
	f.endOnStop["sub1"] = true
	f.streams["sub1"] = []domain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: domain.ChunkGenStart},
		{Seq: 2, Gen: 1, Round: 2, Kind: domain.ChunkRound},
		{Seq: 3, Gen: 1, Round: 3, Kind: domain.ChunkRound},
	}
	// Foreground child cannot be cancelled via task route.
	f.execs["fg1"] = domain.Snapshot{
		ID: "fg1", Kind: domain.KindTool, Parent: "r1", Root: "r1",
		Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
		FenceKey:  "exec:fg1", Delivery: domain.Foreground, State: domain.StateLive,
		StartedAt: t0, Label: domain.Label{Tool: "exec_command", Call: "call_fg1"},
	}
	f.trees["fg1"] = "tree1"

	mux, _ := buildTasksMux(t, f, t0.Add(time.Minute))

	if code, _ := call(t, mux, "", "POST", "/trees/tree1/tasks/sub1/cancel"); code != 401 {
		t.Fatalf("unauth = %d, want 401", code)
	}
	if code, _ := call(t, mux, "o1", "POST", "/trees/tree1/tasks/a%20b/cancel"); code != 400 {
		t.Fatalf("bad task id = %d, want 400", code)
	}
	if code, _ := call(t, mux, "o2", "POST", "/trees/tree1/tasks/sub1/cancel"); code != 404 {
		t.Fatalf("foreign owner = %d, want 404", code)
	}
	if code, _ := call(t, mux, "o1", "POST", "/trees/other/tasks/sub1/cancel"); code != 404 {
		t.Fatalf("wrong tree = %d, want 404", code)
	}
	if code, _ := call(t, mux, "o1", "POST", "/trees/tree1/tasks/fg1/cancel"); code != 404 {
		t.Fatalf("foreground task = %d, want 404", code)
	}
	if code, _ := call(t, mux, "o1", "POST", "/trees/tree1/tasks/missing/cancel"); code != 404 {
		t.Fatalf("missing task = %d, want 404", code)
	}

	code, body := call(t, mux, "o1", "POST", "/trees/tree1/tasks/sub1/cancel")
	if code != 200 {
		t.Fatalf("cancel = %d %s", code, body)
	}
	if f.subStreamCalled != 0 {
		t.Fatalf("cancel called SubscribeStream %d times, want 0", f.subStreamCalled)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if got["id"] != "sub1" || got["status"] != "cancelled" || got["rounds"] != float64(2) ||
		got["cancel_requested_at"] != "2026-10-30T12:01:00Z" || got["finished_at"] != "2026-10-30T12:01:00Z" {
		t.Fatalf("cancel body = %v", got)
	}
}

func TestTaskRoundsNonBlockingDurableAndLive(t *testing.T) {
	t0 := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
	f := newTaskFake()
	// Live unsealed sub-agent with 5 durable chunks across > ReadBatch (2) in
	// round 2, plus an unflushed round 3 close sitting in LiveHub only.
	f.execs["live1"] = domain.Snapshot{
		ID: "live1", Kind: domain.KindRun, Parent: "r1", Root: "r1",
		Placement: domain.Placement{Owner: "o1", Branch: "b1", RootRun: "r1"},
		FenceKey:  "writer:b2", Work: "w1", Delivery: domain.Background, State: domain.StateLive,
		StartedAt: t0, Label: domain.Label{Tool: "Agent", Call: "call_live1"},
	}
	f.trees["live1"] = "tree1"
	f.streams["live1"] = []domain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: domain.ChunkGenStart},
		{Seq: 2, Gen: 1, Round: 2, Kind: domain.ChunkRound},
		{Seq: 3, Gen: 1, Round: 2, Kind: domain.ChunkData, Payload: []byte(`{"type":"TEXT_MESSAGE_START","messageId":"m2"}`)},
		{Seq: 4, Gen: 1, Round: 2, Kind: domain.ChunkData, Payload: []byte(`{"type":"TEXT_MESSAGE_CONTENT","messageId":"m2","delta":"hi"}`)},
		{Seq: 5, Gen: 1, Round: 2, Kind: domain.ChunkData, Payload: []byte(`{"type":"TEXT_MESSAGE_END","messageId":"m2"}`)},
	}

	mux, svc := buildTasksMux(t, f, t0)

	// Durable paginated read counts 2 rounds without subscribing or blocking.
	code, body := call(t, mux, "o1", "GET", "/trees/tree1/tasks")
	if code != 200 {
		t.Fatalf("durable list = %d %s", code, body)
	}
	var got struct {
		Tasks []map[string]any `json:"tasks"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 1 || got.Tasks[0]["rounds"] != float64(2) {
		t.Fatalf("durable live task = %v", got.Tasks)
	}
	if f.subStreamCalled != 0 {
		t.Fatalf("SubscribeStream called %d times, want 0", f.subStreamCalled)
	}

	// Publish unflushed round 3 completion in LiveHub (never flushed to durable
	// store, stream never sealed): still returns immediately with rounds=3.
	svc.Hub().Publish("live1", []domain.Chunk{
		f.streams["live1"][4],
		{Seq: 6, Gen: 1, Round: 3, Kind: domain.ChunkRound},
		{Seq: 7, Gen: 1, Round: 3, Kind: domain.ChunkData, Payload: []byte(`{"type":"TOOL_CALL_END","toolCallId":"tc3"}`)},
	})
	code, body = call(t, mux, "o1", "GET", "/trees/tree1/tasks")
	if code != 200 {
		t.Fatalf("live list = %d %s", code, body)
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Tasks) != 1 || got.Tasks[0]["rounds"] != float64(3) {
		t.Fatalf("unflushed live task = %v", got.Tasks)
	}
	if f.subStreamCalled != 0 {
		t.Fatalf("SubscribeStream called %d times after live publish, want 0", f.subStreamCalled)
	}
}
