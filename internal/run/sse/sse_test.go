package sse_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agentapp "github.com/mochyai/mochy/internal/agent/app"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/blob/localfs"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	executiondata "github.com/mochyai/mochy/internal/execution/data"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modelsql "github.com/mochyai/mochy/internal/model/data/sql"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/run/agui/aguitest"
	runapp "github.com/mochyai/mochy/internal/run/app"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/run/sse"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func TestMain(m *testing.M) { os.Exit(matrix.Main(m)) }

type sseFrame struct {
	id string
	ev map[string]any
}

func (f sseFrame) typ() string  { s, _ := f.ev["type"].(string); return s }
func (f sseFrame) name() string { s, _ := f.ev["name"].(string); return s }

func parseSSE(t *testing.T, r io.Reader) []sseFrame {
	t.Helper()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	var out []sseFrame
	var id string
	var data []string
	flush := func() {
		if len(data) == 0 {
			id = ""
			return
		}
		raw := strings.Join(data, "\n")
		var ev map[string]any
		if err := json.Unmarshal([]byte(raw), &ev); err != nil {
			t.Fatalf("decode sse data %q: %v", raw, err)
		}
		out = append(out, sseFrame{id: id, ev: ev})
		id, data = "", nil
	}
	for sc.Scan() {
		line := sc.Text()
		switch {
		case line == "":
			flush()
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "id: "):
			id = strings.TrimPrefix(line, "id: ")
		case strings.HasPrefix(line, "data: "):
			data = append(data, strings.TrimPrefix(line, "data: "))
		}
	}
	flush()
	if err := sc.Err(); err != nil {
		t.Fatalf("scan sse: %v", err)
	}
	return out
}

type fixture struct {
	db      store.DB
	clk     *logicalclock.Clock
	exec    *execapp.Service
	runs    *runapp.Runs
	queries *runapp.Queries
	files   *filesapp.Keys
	catalog *modelapp.Catalog
	work    *workapp.Queue
	handler http.Handler
	modelID modeldomain.ModelID
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	return newFixtureReading(t, 0)
}

// newFixtureReading is newFixture whose Follow reads up to batch chunks at
// a time, the default when batch is 0.
func newFixtureReading(t *testing.T, batch int) *fixture {
	t.Helper()
	t0 := time.Date(2026, 11, 22, 12, 0, 0, 0, time.UTC)
	clk := logicalclock.New(t0)
	migs := []store.Migrations{
		workdata.Migrations(), executiondata.Migrations(), filesdata.Migrations(), modelsql.Migrations(),
	}
	db, err := sqlite.Open(context.Background(), matrix.Storage(t, store.EngineSQLite, migs), migs)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	ws := workdata.New(db, workdata.Options{Kinds: func(workdomain.KindName) (workdomain.KindSpec, error) {
		return workdomain.KindSpec{
			MaxAttempts: 3, Timeout: time.Minute, Retention: time.Hour,
			Backoff:  workdomain.BackoffPolicy{Base: time.Second, Cap: time.Minute},
			FenceKey: func(id workdomain.ItemID, _ []byte) string { return "item:" + string(id) },
		}, nil
	}})
	q := workapp.NewQueue(ws, clk)
	es, err := executiondata.New(db, executiondata.BatchOptions{RunsAtCut: true})
	if err != nil {
		t.Fatal(err)
	}
	execSvc, err := execapp.New(execapp.Deps{
		Tx: db, Bind: es.Bind, Leases: db.Leases(), Holds: db.Process(),
		Batcher: es.Batcher(), Tail: es, Hints: db.Hints(), Work: q, Clock: clk, Runs: es.Runs(), ReadBatch: batch,
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var batchWG sync.WaitGroup
	batchErr := make(chan error, 1)
	batchWG.Go(func() { batchErr <- es.Batcher().Run(ctx) })
	t.Cleanup(func() {
		cancel()
		batchWG.Wait()
		if err := <-batchErr; err != nil {
			t.Errorf("batcher: %v", err)
		}
	})

	blobs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = blobs.Close() })
	fcfg, err := filesapp.DeploymentConfig(10<<20, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	fkeys := filesapp.NewKeys(db, filesapp.Binder{Rows: filesdata.Bind, Work: q}, blobs, true, clk, fcfg)

	chRepo := modelsql.NewChannels(db)
	catRepo := modelsql.NewCatalog(db)
	rtRepo := modelsql.NewRoutes(db)
	catalog := modelapp.NewCatalog(catRepo, chRepo, rtRepo)
	mv, err := catalog.CreateModel(context.Background(), modelapp.CreateModelInput{
		Scope: modeldomain.OwnerScope("o1"), Key: "claude-native", Name: "Claude Native",
	})
	if err != nil {
		t.Fatal(err)
	}

	runs := runapp.NewRuns(execSvc)
	queries := runapp.NewQueries(runs)
	h := http.NewServeMux()
	sse.Register(h, sse.Config{
		Queries: queries, Exec: execSvc, Files: fkeys, Models: catalog, Clock: clk,
	})
	return &fixture{
		db: db, clk: clk, exec: execSvc, runs: runs, queries: queries,
		files: fkeys, catalog: catalog, work: q, handler: h, modelID: mv.ID,
	}
}

type startedExec struct {
	runID   kernel.RunID
	execID  kernel.ExecID
	lease   kernel.LeaseRef
	attempt *execapp.Attempt
}

func (f *fixture) startRun(t *testing.T, owner kernel.OwnerID, tree kernel.TreeID, branch kernel.BranchID, runID kernel.RunID, admitKey string, mode agentdomain.Mode, agentID agentdomain.PresetID, agentName string) startedExec {
	t.Helper()
	ctx := context.Background()
	rc := agentdomain.RunConfig{
		Source: agentdomain.PresetRef{ID: agentID},
		Name:   agentName,
		Mode:   mode,
		Model:  agentdomain.CatalogModelID(f.modelID),
	}
	cfgBody, err := agentapp.EncodeRunConfig(rc, nil)
	if err != nil {
		t.Fatal(err)
	}
	execID := kernel.ExecOf(runID)
	var itemID workdomain.ItemID
	err = f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var werr error
		itemID, _, werr = f.work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
			Kind: "test.run", Key: workdomain.DedupeKey(runID), Payload: []byte("{}"),
		})
		if werr != nil {
			return werr
		}
		row := execapp.RunRow{
			ID: execID, Owner: owner, Tree: tree, Branch: branch, Kind: string(rundomain.KindUser),
			AdmitKey: admitKey, ConfigBody: cfgBody, Mode: string(mode),
			Root: execID, RootBranch: branch, AdmittedAt: f.clk.Now(),
		}
		cmd := execapp.StartCmd{
			ID: execID, Kind: execdomain.KindRun, Delivery: execdomain.Foreground,
			Work: itemID, Owner: owner, Branch: branch, RootRun: runID,
		}
		_, err := f.exec.AdmitRunIn(ctx, f.exec.Unit(tx), row, cmd)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return f.openAttempt(t, runID, execID, kernel.WriterKey(branch), 1, "")
}

func (f *fixture) openAttempt(t *testing.T, runID kernel.RunID, execID kernel.ExecID, fenceKey string, round int, kept kernel.NodeID) startedExec {
	t.Helper()
	ctx := context.Background()
	_, done := f.db.Process().Hold(ctx, fenceKey)
	t.Cleanup(done)
	var lease kernel.LeaseRef
	err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var lerr error
		lease, lerr = f.db.Leases().Acquire(tx, fenceKey)
		return lerr
	})
	if err != nil {
		t.Fatal(err)
	}
	var att *execapp.Attempt
	if kept != "" {
		err = f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var aerr error
			att, aerr = f.exec.OpenAttemptIn(ctx, f.exec.Unit(tx), execID, lease, round, false, nil, kept)
			return aerr
		})
	} else {
		att, err = f.exec.OpenAttempt(ctx, execID, lease, round, false, nil)
	}
	if err != nil {
		t.Fatal(err)
	}
	return startedExec{runID: runID, execID: execID, lease: lease, attempt: att}
}

func (f *fixture) emit(t *testing.T, se startedExec, ev runevent.Event) {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.exec.EmitEvent(se.lease, b); err != nil {
		t.Fatal(err)
	}
}

// cut runs the cut in a CutTx, as the run loop does: the batcher runs, and
// a cut that finds the stream's chunks in its flush reruns once it lands.
func (f *fixture) cut(t *testing.T, se startedExec) {
	t.Helper()
	ctx := context.Background()
	err := f.exec.CutTx(ctx, se.lease, func() error {
		return f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return f.exec.CutRoundIn(ctx, f.exec.Unit(tx), se.attempt)
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) endExec(t *testing.T, se startedExec, o execdomain.Outcome) {
	t.Helper()
	if err := f.exec.End(context.Background(), se.attempt, o, execdomain.ResultRef{}); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) releaseLease(t *testing.T, se startedExec) {
	t.Helper()
	err := f.db.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
		return f.db.Leases().Release(tx, se.lease)
	})
	if err != nil {
		t.Fatal(err)
	}
}

type notifyWriter struct {
	mu     sync.Mutex
	header http.Header
	code   int
	buf    bytes.Buffer
	notify chan struct{}
}

func newNotifyWriter() *notifyWriter {
	return &notifyWriter{header: http.Header{}, notify: make(chan struct{}, 1)}
}

func (w *notifyWriter) Header() http.Header        { return w.header }
func (w *notifyWriter) WriteHeader(statusCode int) { w.mu.Lock(); w.code = statusCode; w.mu.Unlock() }
func (w *notifyWriter) Flush()                     { w.signal() }
func (w *notifyWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	n, err := w.buf.Write(p)
	w.mu.Unlock()
	w.signal()
	return n, err
}
func (w *notifyWriter) signal() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}
func (w *notifyWriter) body() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.String()
}
func (w *notifyWriter) waitFor(t *testing.T, substr string) {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		if strings.Contains(w.body(), substr) {
			return
		}
		select {
		case <-w.notify:
		case <-deadline.C:
			t.Fatalf("timed out waiting for %q; got:\n%s", substr, w.body())
		}
	}
}

// get reads a stream in profile 2, and reads it again in profile 3, which
// must then keep AG-UI 1.0.
func (f *fixture) get(t *testing.T, path, owner, lastID string) *httptest.ResponseRecorder {
	t.Helper()
	rec := f.getProfile(t, path, owner, lastID)
	rec3 := f.getProfile(t, profile3Path(path), owner, lastID)
	if rec3.Code != rec.Code {
		t.Fatalf("profile 3 status %d, profile 2 %d", rec3.Code, rec.Code)
	}
	if rec3.Code == http.StatusOK {
		aguitest.CheckStream(t, rec3.Body.Bytes())
	}
	return rec
}

// profile3Path is path asking for profile 3.
func profile3Path(path string) string {
	if strings.Contains(path, "?") {
		return path + "&profile=3"
	}
	return path + "?profile=3"
}

func (f *fixture) getProfile(t *testing.T, path, owner, lastID string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	if owner != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: kernel.OwnerID(owner)}))
	}
	if lastID != "" {
		req.Header.Set("Last-Event-ID", lastID)
	}
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)
	return rec
}

func TestFreshCompletedAndCancelledStreams(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Planner")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "hello"))
	f.emit(t, se, runevent.NewTextMessageEnd("m1"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	// Fresh open on completed run replays all events + RUN_FINISHED.
	rec := f.get(t, "/branches/b1/events", "o1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("fresh completed = %d %s", rec.Code, rec.Body.String())
	}
	frames := parseSSE(t, rec.Body)
	if len(frames) < 5 {
		t.Fatalf("frames = %+v", frames)
	}
	s := frames[0].ev
	if s["type"] != "RUN_STARTED" || s["threadId"] != "t1" || s["sessionId"] != "b1" ||
		s["runId"] != "admit-1" || s["execId"] != "r1" || s["agentId"] != "agent_1" ||
		s["agentName"] != "Planner" || s["mode"] != "agent" || s["model"] != "claude-native" ||
		s["protocolVersion"] != "2.0" || s["timestamp"] != float64(f.clk.Now().UnixMilli()) {
		t.Fatalf("RUN_STARTED = %+v", s)
	}
	last := frames[len(frames)-1]
	if last.typ() != "RUN_FINISHED" || last.id == "" {
		t.Fatalf("terminal = %+v, want RUN_FINISHED with id", last)
	}

	// Reconnecting with Last-Event-ID at/past Seal returns 404.
	if rec404 := f.get(t, "/branches/b1/events", "o1", last.id); rec404.Code != http.StatusNotFound {
		t.Fatalf("past seal = %d, want 404", rec404.Code)
	}
	// ?cursor= fallback also returns 404 past Seal.
	if rec404 := f.get(t, "/branches/b1/events?cursor="+last.id, "o1", ""); rec404.Code != http.StatusNotFound {
		t.Fatalf("?cursor past seal = %d, want 404", rec404.Code)
	}

	// Cancelled run emits RUN_ERROR(cancelled), never RUN_FINISHED, and closes open text.
	se2 := f.startRun(t, "o1", "t2", "b2", "r2", "admit-2", agentdomain.ModeChat, "builtin:chat", "Chat")
	f.emit(t, se2, runevent.NewTextMessageStart("m2"))
	f.emit(t, se2, runevent.NewTextMessageContent("m2", "partial"))
	f.cut(t, se2)
	f.endExec(t, se2, execdomain.Outcome{Status: execdomain.Cancelled, Reason: "user_stop"})

	rec2 := f.get(t, "/branches/b2/events?run=r2", "o1", "")
	if rec2.Code != http.StatusOK {
		t.Fatalf("cancelled stream = %d", rec2.Code)
	}
	frames2 := parseSSE(t, rec2.Body)
	if _, hasAgent := frames2[0].ev["agentId"]; hasAgent {
		t.Fatalf("chat mode should omit agentId: %+v", frames2[0].ev)
	}
	if got := frames2[len(frames2)-2].typ(); got != "TEXT_MESSAGE_END" {
		t.Fatalf("before terminal = %q, want TEXT_MESSAGE_END close", got)
	}
	term := frames2[len(frames2)-1].ev
	if term["type"] != "RUN_ERROR" || term["code"] != "cancelled" || term["message"] != "run was cancelled" {
		t.Fatalf("cancelled terminal = %+v, want RUN_ERROR(cancelled)", term)
	}

	// Auth and validation errors.
	if r := f.get(t, "/branches/b1/events", "", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("unauth = %d, want 401", r.Code)
	}
	if r := f.get(t, "/branches/b1/events", "o2", ""); r.Code != http.StatusNotFound {
		t.Fatalf("foreign = %d, want 404", r.Code)
	}
	if r := f.get(t, "/branches/b1/events", "o1", "bad-cursor"); r.Code != http.StatusBadRequest {
		t.Fatalf("bad cursor = %d, want 400", r.Code)
	}
	if r := f.get(t, "/branches/b1/events?run=r2", "o1", ""); r.Code != http.StatusNotFound {
		t.Fatalf("wrong branch for ?run = %d, want 404", r.Code)
	}
}

func TestResumeFromRoundAndReplayEnd(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k-round", agentdomain.ModeAgent, "", "")
	// Round 1: tool call + commit + tool result.
	f.emit(t, se, runevent.NewToolCallStart("tc1", "Read", "m1"))
	f.emit(t, se, runevent.NewToolCallArgs("tc1", `{"p":"a"}`))
	f.emit(t, se, runevent.NewToolCallEnd("tc1"))
	f.cut(t, se)
	f.emit(t, se, runevent.NewToolCallResult("tr1", "tc1", "file body"))
	// Round 2 mark with After="m1", followed by text + seal.
	if _, err := f.exec.OpenRound(se.lease, 2, "m1"); err != nil {
		t.Fatal(err)
	}
	f.cut(t, se)
	f.emit(t, se, runevent.NewTextMessageStart("m2"))
	f.emit(t, se, runevent.NewTextMessageContent("m2", "done"))
	f.emit(t, se, runevent.NewTextMessageEnd("m2"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	rec := f.get(t, "/branches/b1/events?from=round", "o1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("from=round = %d %s", rec.Code, rec.Body.String())
	}
	frames := parseSSE(t, rec.Body)
	if frames[0].ev["roundAfter"] != "m1" || frames[0].ev["resumeCursor"] == "" || frames[0].ev["liveCursor"] == "" {
		t.Fatalf("RUN_STARTED = %+v", frames[0].ev)
	}
	var types []string
	for _, fr := range frames[1:] {
		if fr.typ() == "CUSTOM" {
			types = append(types, "CUSTOM:"+fr.name())
		} else {
			types = append(types, fr.typ())
		}
	}
	// settle includes tr1 (TOOL_CALL_RESULT) after round 1 commit, skips round 1 TOOL_CALL_START,
	// shows round 2 text, emits replay_end before RUN_FINISHED.
	joined := strings.Join(types, ",")
	want := "TOOL_CALL_RESULT,TEXT_MESSAGE_START,TEXT_MESSAGE_CONTENT,TEXT_MESSAGE_END,CUSTOM:replay_end,RUN_FINISHED"
	if joined != want {
		t.Fatalf("from=round sequence = %s\nwant %s", joined, want)
	}
}

func TestGenRestartRoundDiscardAndQuestionID(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se1 := f.startRun(t, "o1", "t1", "b1", "r1", "k-gen", agentdomain.ModeAgent, "", "")
	f.emit(t, se1, runevent.NewTextMessageStart("m1"))
	f.emit(t, se1, runevent.NewTextMessageContent("m1", "half"))
	exp := int64(25000)
	askEv, err := runevent.NewCustom(runevent.AskUserQuestionName, runevent.AskUserQuestion{
		QuestionID: "q_keep_me", ToolCallID: "tc_ask", Status: runevent.QuestionPending,
		ExpiresInMS: &exp, TimeoutMS: 30000,
	})
	if err != nil {
		t.Fatal(err)
	}
	f.emit(t, se1, askEv)
	f.cut(t, se1)
	f.releaseLease(t, se1)

	// Gen 2 takes over round 1, preserving m1 as kept.
	se2 := f.openAttempt(t, "r1", "r1", kernel.WriterKey("b1"), 1, "m1")
	f.emit(t, se2, runevent.NewTextMessageStart("m2"))
	f.emit(t, se2, runevent.NewTextMessageContent("m2", "final"))
	f.emit(t, se2, runevent.NewTextMessageEnd("m2"))
	f.cut(t, se2)
	f.endExec(t, se2, execdomain.Outcome{Status: execdomain.Completed})

	rec := f.get(t, "/branches/b1/events", "o1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	frames := parseSSE(t, rec.Body)
	var sawDiscard, sawReemitAsk bool
	var discardID, askID string
	for _, fr := range frames {
		if fr.typ() == "CUSTOM" && fr.name() == sse.RoundDiscardName {
			val, _ := fr.ev["value"].(map[string]any)
			if val["message_id"] == "m1" && val["preserved"] == true {
				sawDiscard = true
				discardID = fr.id
			}
		}
		if fr.typ() == "CUSTOM" && fr.name() == runevent.AskUserQuestionName && sawDiscard {
			val, _ := fr.ev["value"].(map[string]any)
			if val["question_id"] == "q_keep_me" && val["tool_call_id"] == "tc_ask" && val["expires_in_ms"] == nil {
				sawReemitAsk = true
				askID = fr.id
			}
		}
	}
	if !sawDiscard || !sawReemitAsk {
		t.Fatalf("sawDiscard=%v sawReemitAsk=%v frames=%+v", sawDiscard, sawReemitAsk, frames)
	}
	if discardID != "" || askID == "" {
		t.Fatalf("kept+asked restart ids: discardID=%q askID=%q, want empty discardID and non-empty askID", discardID, askID)
	}

	t.Run("kept without pending questions keeps id on round_discard", func(t *testing.T) {
		f2 := newFixture(t)
		se1 := f2.startRun(t, "o1", "t1", "b1", "r1", "k-kept", agentdomain.ModeAgent, "", "")
		f2.emit(t, se1, runevent.NewTextMessageStart("m1"))
		f2.emit(t, se1, runevent.NewTextMessageContent("m1", "half"))
		f2.cut(t, se1)
		f2.releaseLease(t, se1)

		se2 := f2.openAttempt(t, "r1", "r1", kernel.WriterKey("b1"), 1, "m1")
		f2.endExec(t, se2, execdomain.Outcome{Status: execdomain.Completed})

		rec := f2.get(t, "/branches/b1/events", "o1", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		var found bool
		for _, fr := range parseSSE(t, rec.Body) {
			if fr.typ() == "CUSTOM" && fr.name() == sse.RoundDiscardName {
				found = true
				if fr.id == "" {
					t.Fatalf("kept-only round_discard omitted SSE id: %+v", fr)
				}
			}
		}
		if !found {
			t.Fatalf("expected round_discard frame")
		}
	})

	t.Run("restart with open message and multiple questions stamps id only on final frame", func(t *testing.T) {
		f3 := newFixture(t)
		se1 := f3.startRun(t, "o1", "t1", "b1", "r1", "k-multi", agentdomain.ModeAgent, "", "")
		f3.emit(t, se1, runevent.NewTextMessageStart("m1"))
		f3.emit(t, se1, runevent.NewTextMessageContent("m1", "half"))
		for _, q := range []struct{ id, call string }{{"q1", "tc1"}, {"q2", "tc2"}} {
			ev, err := runevent.NewCustom(runevent.AskUserQuestionName, runevent.AskUserQuestion{
				QuestionID: q.id, ToolCallID: q.call, Status: runevent.QuestionPending,
			})
			if err != nil {
				t.Fatal(err)
			}
			f3.emit(t, se1, ev)
		}
		f3.cut(t, se1)
		f3.releaseLease(t, se1)

		se2 := f3.openAttempt(t, "r1", "r1", kernel.WriterKey("b1"), 1, "")
		f3.endExec(t, se2, execdomain.Outcome{Status: execdomain.Completed})

		rec := f3.get(t, "/branches/b1/events", "o1", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		var restartFrames []sseFrame
		inRestart := false
		for _, fr := range parseSSE(t, rec.Body) {
			if fr.typ() == "CUSTOM" && fr.name() == sse.RoundDiscardName {
				inRestart = true
			}
			if inRestart && fr.typ() == "CUSTOM" && fr.name() != sse.ReplayEndName {
				restartFrames = append(restartFrames, fr)
			}
		}
		if len(restartFrames) != 3 {
			t.Fatalf("restartFrames = %+v, want [round_discard, q1, q2]", restartFrames)
		}
		if restartFrames[0].id != "" || restartFrames[1].id != "" || restartFrames[2].id == "" {
			t.Fatalf("restart frame ids = [%q, %q, %q], want empty on first two and non-empty on last",
				restartFrames[0].id, restartFrames[1].id, restartFrames[2].id)
		}
	})
}

func TestBlobSigningNativeUsageAndInbox(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	key, err := f.files.PutImage(context.Background(), "o1", "image/png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\nimg")))
	if err != nil {
		t.Fatal(err)
	}
	otherKey, err := f.files.PutImage(context.Background(), "o2", "image/png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\nimg")))
	if err != nil {
		t.Fatal(err)
	}
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k-blob", agentdomain.ModeAgent, "", "")

	imgEv, _ := runevent.NewCustom(runevent.ImageContentName, map[string]any{
		"messageId": "m1", "mime_type": "image/png", "key": key,
	})
	badImgEv, _ := runevent.NewCustom(runevent.ImageContentName, map[string]any{
		"messageId": "m1", "mime_type": "image/png", "key": otherKey,
	})
	metaEv, _ := runevent.NewCustom(runevent.ToolResultMetadataName, map[string]any{
		"tool_call_id": "tc1",
		"images":       []map[string]any{{"key": key, "mime_type": "image/png"}},
	})
	usageEv, _ := runevent.NewCustom(runevent.MessageUsageName, runevent.MessageUsage{
		MessageID: "m1", Usage: runevent.Usage{Input: 100, CacheRead: 40, Output: 25, Total: 125},
	})
	inboxEv, _ := runevent.NewCustom(runevent.InboxDeliveredName, runevent.InboxEntry{
		Item: "it1", Seq: 1, Kind: runevent.InboxUserMessage, Key: "sub1", MessageID: "inbox_1",
		Message: json.RawMessage(`{"id":"inbox_1","role":"user","content":"pic"}`),
		Files:   []string{"image/png;" + key, "data:image/png;base64,abc"},
		Quoted:  []*resourceuri.AttachmentRef{{Node: "n1", Index: 1}, nil},
	})
	f.emit(t, se, imgEv)
	f.emit(t, se, badImgEv)
	f.emit(t, se, metaEv)
	f.emit(t, se, usageEv)
	f.emit(t, se, inboxEv)
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	rec := f.get(t, "/branches/b1/events", "o1", "")
	frames := parseSSE(t, rec.Body)
	var imgCount int
	var sawImg, sawUnsigned, sawMeta, sawUsage, sawInbox bool
	for _, fr := range frames {
		if fr.typ() != "CUSTOM" {
			continue
		}
		val, _ := fr.ev["value"].(map[string]any)
		switch fr.name() {
		case runevent.ImageContentName:
			imgCount++
			u, _ := val["url"].(string)
			_, hasKey := val["key"]
			_, hasURL := val["url"]
			switch val["s3_key"] {
			case key:
				sawImg = strings.HasPrefix(u, "/api/blob/") && !hasKey
			case otherKey:
				sawUnsigned = !hasURL && !hasKey
			}
		case runevent.ToolResultMetadataName:
			imgs, _ := val["images"].([]any)
			if len(imgs) == 1 {
				im, _ := imgs[0].(map[string]any)
				u, _ := im["url"].(string)
				_, hasKey := im["key"]
				sawMeta = strings.HasPrefix(u, "/api/blob/") && !hasKey
			}
		case runevent.MessageUsageName:
			u, _ := val["usage"].(map[string]any)
			sawUsage = u["input"] == float64(100) && u["cache_read"] == float64(40) && u["output"] == float64(25)
		case runevent.InboxDeliveredName:
			files, _ := val["files"].([]any)
			if len(files) == 2 {
				u0, _ := files[0].(string)
				u1, _ := files[1].(string)
				refs, _ := val["quoted_refs"].([]any)
				_, stored := val["quoted"]
				sawInbox = strings.HasPrefix(u0, "/api/blob/") && u1 == "data:image/png;base64,abc" &&
					len(refs) == 2 && refs[0] == "attachment:/n1/1" && refs[1] == "" && !stored
			}
		}
	}
	if imgCount != 2 || !sawImg || !sawUnsigned || !sawMeta || !sawUsage || !sawInbox {
		t.Fatalf("profile 2: imgCount=%d sawImg=%v sawUnsigned=%v sawMeta=%v sawUsage=%v sawInbox=%v frames=%+v",
			imgCount, sawImg, sawUnsigned, sawMeta, sawUsage, sawInbox, frames)
	}

	rec3 := f.getProfile(t, "/branches/b1/events?profile=3", "o1", "")
	frames3 := parseSSE(t, rec3.Body)
	var p3ImgCount int
	var p3Img, p3Meta bool
	for _, fr := range frames3 {
		if fr.typ() != "CUSTOM" {
			continue
		}
		val, _ := fr.ev["value"].(map[string]any)
		switch fr.name() {
		case "mochy." + runevent.ImageContentName:
			p3ImgCount++
			u, _ := val["url"].(string)
			_, hasKey := val["key"]
			if val["s3_key"] == key {
				p3Img = val["message_id"] == "m1" && strings.HasPrefix(u, "/api/blob/") && !hasKey
			}
		case "mochy." + runevent.ToolResultMetadataName:
			imgs, _ := val["images"].([]any)
			if len(imgs) == 1 {
				im, _ := imgs[0].(map[string]any)
				u, _ := im["url"].(string)
				_, hasKey := im["key"]
				p3Meta = strings.HasPrefix(u, "/api/blob/") && !hasKey
			}
		}
	}
	if p3ImgCount != 2 || !p3Img || !p3Meta {
		t.Fatalf("profile 3: imgCount=%d p3Img=%v p3Meta=%v frames=%+v", p3ImgCount, p3Img, p3Meta, frames3)
	}
}

func TestForegroundSubagentAndTransferProgress(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	parent := f.startRun(t, "o1", "t1", "b1", "r-parent", "k-par", agentdomain.ModeAgent, "", "")

	// Start child sub-agent run and child cloud_pull execution under parent.
	ctx := context.Background()
	startChild := func(id kernel.ExecID, kind execdomain.Kind, branch kernel.BranchID, toolName, callID string) startedExec {
		var itemID workdomain.ItemID
		var started *execdomain.Execution
		err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			var werr error
			itemID, _, werr = f.work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
				Kind: "test.child", Key: workdomain.DedupeKey(id), Payload: []byte("{}"),
			})
			if werr != nil {
				return werr
			}
			cmd := execapp.StartCmd{
				ID: id, Kind: kind, Delivery: execdomain.Foreground, Work: itemID,
				Owner: "o1", Branch: branch, RootRun: "r-parent", Parent: parent.execID,
				Label: execdomain.Label{Tool: toolName, Call: callID},
			}
			var serr error
			started, _, serr = f.exec.StartIn(ctx, f.exec.Unit(tx), cmd)
			return serr
		})
		if err != nil {
			t.Fatal(err)
		}
		return f.openAttempt(t, "r-parent", id, started.FenceKey(), 1, "")
	}

	sub := startChild("child-sub", execdomain.KindRun, "b-sub", runapp.AgentTool, "call-sub")
	xfer := startChild("child-xfer", execdomain.KindTool, "", toolsdomain.ToolCloudPull, "call-pull")

	// Parent opens both calls while children are still running.
	f.emit(t, parent, runevent.NewToolCallStart("call-sub", runapp.AgentTool, "pm1"))
	f.emit(t, parent, runevent.NewToolCallStart("call-pull", toolsdomain.ToolCloudPull, "pm1"))
	f.cut(t, parent)

	nw := newNotifyWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest("GET", "/branches/b1/events", nil).WithContext(
			identity.WithPrincipal(context.Background(), kernel.Principal{Owner: "o1"}),
		)
		f.handler.ServeHTTP(nw, req)
	}()

	// Wait until parent TOOL_CALL_STARTs have opened both progress watchers.
	nw.waitFor(t, `"call-pull"`)

	// Emit sub-agent round completion and cloud_pull transfer progress while live.
	f.emit(t, sub, runevent.NewTextMessageStart("sm1"))
	f.emit(t, sub, runevent.NewTextMessageEnd("sm1"))
	f.cut(t, sub)
	progEv, _ := runevent.NewCustom("tool_progress", tool.Progress{Done: 2, Total: 5, Bytes: 200, TotalBytes: 500})
	f.emit(t, xfer, progEv)
	f.cut(t, xfer)

	nw.waitFor(t, `"round":1`)
	nw.waitFor(t, `"total_bytes":500`)

	// End children and settle parent calls (without explicit TOOL_CALL_END,
	// exercising TOOL_CALL_END synthesis too).
	f.endExec(t, sub, execdomain.Outcome{Status: execdomain.Completed})
	f.endExec(t, xfer, execdomain.Outcome{Status: execdomain.Completed})
	f.emit(t, parent, runevent.NewToolCallResult("pr1", "call-sub", "sub done"))
	f.emit(t, parent, runevent.NewToolCallResult("pr2", "call-pull", "pull done"))
	f.cut(t, parent)
	f.endExec(t, parent, execdomain.Outcome{Status: execdomain.Completed})
	<-done

	frames := parseSSE(t, strings.NewReader(nw.body()))
	var sawSubProg, sawPullProg, sawSynthEnd bool
	for _, fr := range frames {
		if fr.typ() == "TOOL_CALL_END" && fr.ev["toolCallId"] == "call-sub" {
			sawSynthEnd = true
		}
		if fr.typ() == "CUSTOM" && fr.name() == "tool_progress" {
			val, _ := fr.ev["value"].(map[string]any)
			if val["tool_call_id"] == "call-sub" && val["round"] == float64(1) {
				sawSubProg = true
			}
			if val["tool_call_id"] == "call-pull" && val["done"] == float64(2) && val["total"] == float64(5) && val["total_bytes"] == float64(500) {
				sawPullProg = true
			}
		}
	}
	if !sawSubProg || !sawPullProg || !sawSynthEnd {
		t.Fatalf("sawSubProg=%v sawPullProg=%v sawSynthEnd=%v frames=%+v", sawSubProg, sawPullProg, sawSynthEnd, frames)
	}
}

func TestDrainAbortsHandler(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r-drain", "k-drain", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.cut(t, se)

	ctx, cancel := context.WithCancelCause(context.Background())
	req := httptest.NewRequest("GET", "/branches/b1/events", nil).WithContext(
		identity.WithPrincipal(ctx, kernel.Principal{Owner: "o1"}),
	)
	nw := newNotifyWriter()
	recCh := make(chan any, 1)
	go func() {
		defer func() { recCh <- recover() }()
		f.handler.ServeHTTP(nw, req)
	}()
	nw.waitFor(t, `"RUN_STARTED"`)
	cancel(http.ErrServerClosed)

	recovered := <-recCh
	err, _ := recovered.(error)
	if !errors.Is(err, http.ErrAbortHandler) {
		t.Fatalf("drain recovered = %v, want http.ErrAbortHandler", recovered)
	}
}

// A client that stalls while its run is idle ends the stream: the failed
// keepalive ends the handler without waiting for the run's next chunk, and
// with no abort, since the client is already gone.
func TestStalledClientEndsIdleStream(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r-stall", "k-stall", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.cut(t, se)

	req := httptest.NewRequest("GET", "/branches/b1/events", nil).WithContext(
		identity.WithPrincipal(t.Context(), kernel.Principal{Owner: "o1"}),
	)
	sw := &stallWriter{notifyWriter: newNotifyWriter()}
	recCh := make(chan any, 1)
	go func() {
		defer func() { recCh <- recover() }()
		f.handler.ServeHTTP(sw, req)
	}()
	sw.waitFor(t, `"TEXT_MESSAGE_START"`)
	sw.stalled.Store(true)
	select {
	case recovered := <-recCh:
		if recovered != nil {
			t.Fatalf("handler panicked with %v, want a plain return", recovered)
		}
		if !sw.failedKeepalive {
			t.Fatal("handler returned before a keepalive write failed")
		}
	case <-time.After(3 * httpkit.Keepalive):
		t.Fatal("the stream outlived a failed keepalive")
	}
}

// The replay_end event may still follow TEXT_MESSAGE_START. Fail only
// the keepalive comment so a failed replay cannot end the test early.
type stallWriter struct {
	*notifyWriter
	stalled         atomic.Bool
	failedKeepalive bool
}

func (w *stallWriter) Write(p []byte) (int, error) {
	if w.stalled.Load() && bytes.HasPrefix(p, []byte(":")) {
		w.failedKeepalive = true
		return 0, errors.New("write deadline exceeded")
	}
	return w.notifyWriter.Write(p)
}

func TestLostCursorAndMidStreamResume(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	key, err := f.files.PutImage(context.Background(), "o1", "image/png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\nw")))
	if err != nil {
		t.Fatal(err)
	}
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k-res", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "first"))
	wEv, _ := runevent.NewCustom(runevent.InboxWithdrawnName, []runevent.InboxEntry{{
		Item: "it2", Seq: 2, Kind: runevent.InboxUserMessage, Key: "sub2", MessageID: "inbox_2",
		Files: []string{"image/png;" + key},
	}})
	f.emit(t, se, wEv)
	f.emit(t, se, runevent.NewTextMessageContent("m1", "second"))
	f.emit(t, se, runevent.NewTextMessageEnd("m1"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	// Grab cursor of "first" chunk.
	full := parseSSE(t, f.get(t, "/branches/b1/events", "o1", "").Body)
	var firstID string
	for _, fr := range full {
		if fr.typ() == "TEXT_MESSAGE_CONTENT" && fr.ev["delta"] == "first" {
			firstID = fr.id
		}
	}
	if firstID == "" {
		t.Fatalf("missing first chunk id in %+v", full)
	}

	// Mid-stream resume via Last-Event-ID and ?cursor= skips "first", signs inbox_withdrawn, emits replay_end.
	for _, tc := range []struct{ path, hdr string }{
		{"/branches/b1/events", firstID},
		{"/branches/b1/events?cursor=" + firstID, ""},
	} {
		rec := f.get(t, tc.path, "o1", tc.hdr)
		if rec.Code != http.StatusOK {
			t.Fatalf("resume %+v = %d", tc, rec.Code)
		}
		frames := parseSSE(t, rec.Body)
		if frames[0].ev["resumeCursor"] != firstID || frames[0].ev["liveCursor"] == "" {
			t.Fatalf("RUN_STARTED = %+v", frames[0].ev)
		}
		var sawFirst, sawSecond, sawWithdrawnSigned, sawReplayEnd bool
		for _, fr := range frames[1:] {
			if fr.typ() == "TEXT_MESSAGE_CONTENT" && fr.ev["delta"] == "first" {
				sawFirst = true
			}
			if fr.typ() == "TEXT_MESSAGE_CONTENT" && fr.ev["delta"] == "second" {
				sawSecond = true
			}
			if fr.typ() == "CUSTOM" && fr.name() == runevent.InboxWithdrawnName {
				entries, _ := fr.ev["value"].([]any)
				if len(entries) == 1 {
					val, _ := entries[0].(map[string]any)
					files, _ := val["files"].([]any)
					if len(files) == 1 && strings.HasPrefix(files[0].(string), "/api/blob/") {
						sawWithdrawnSigned = true
					}
				}
			}
			if fr.typ() == "CUSTOM" && fr.name() == sse.ReplayEndName {
				sawReplayEnd = true
			}
		}
		if sawFirst || !sawSecond || !sawWithdrawnSigned || !sawReplayEnd {
			t.Fatalf("resume %+v: first=%v second=%v withdrawn=%v replayEnd=%v frames=%+v",
				tc, sawFirst, sawSecond, sawWithdrawnSigned, sawReplayEnd, frames)
		}
	}

	// Wrong-gen cursor triggers Lost: RUN_STARTED without liveCursor then clean stream termination (no panic).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/branches/b1/events", nil).WithContext(
		identity.WithPrincipal(context.Background(), kernel.Principal{Owner: "o1"}),
	)
	req.Header.Set("Last-Event-ID", "99.1")
	var recovered any
	func() {
		defer func() { recovered = recover() }()
		f.handler.ServeHTTP(rec, req)
	}()
	if recovered != nil {
		t.Fatalf("lost recovered = %v, want clean termination (nil)", recovered)
	}
	lostFrames := parseSSE(t, rec.Body)
	if len(lostFrames) != 1 || lostFrames[0].ev["resumeCursor"] != "99.1" || lostFrames[0].ev["liveCursor"] != nil {
		t.Fatalf("lost frames = %+v", lostFrames)
	}
}

func TestProgressSuppressedDuringSilentWarmupAndResetOnDiscard(t *testing.T) {
	t.Parallel()
	t.Run("silent warmup suppresses tool_progress for already-settled calls", func(t *testing.T) {
		f := newFixture(t)
		parent := f.startRun(t, "o1", "t1", "b1", "r-warm", "k-warm", agentdomain.ModeAgent, "", "")
		ctx := context.Background()
		var started *execdomain.Execution
		if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			itemID, _, werr := f.work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
				Kind: "test.child", Key: workdomain.DedupeKey("child-warm"), Payload: []byte("{}"),
			})
			if werr != nil {
				return werr
			}
			var serr error
			started, _, serr = f.exec.StartIn(ctx, f.exec.Unit(tx), execapp.StartCmd{
				ID: "child-warm", Kind: execdomain.KindTool, Delivery: execdomain.Foreground, Work: itemID,
				Owner: "o1", RootRun: "r-warm", Parent: parent.execID,
				Label: execdomain.Label{Tool: toolsdomain.ToolCopy, Call: "c1"},
			})
			return serr
		}); err != nil {
			t.Fatal(err)
		}
		child := f.openAttempt(t, "r-warm", "child-warm", started.FenceKey(), 1, "")
		progEv, _ := runevent.NewCustom("tool_progress", tool.Progress{Done: 1, Total: 2, Bytes: 100, TotalBytes: 200})
		f.emit(t, child, progEv)
		f.cut(t, child)
		f.endExec(t, child, execdomain.Outcome{Status: execdomain.Completed})

		f.emit(t, parent, runevent.NewToolCallStart("c1", toolsdomain.ToolCopy, "m1"))
		f.emit(t, parent, runevent.NewToolCallEnd("c1"))
		f.emit(t, parent, runevent.NewToolCallResult("r1", "c1", "ok"))
		f.emit(t, parent, runevent.NewTextMessageStart("m1"))
		f.emit(t, parent, runevent.NewTextMessageContent("m1", "after-copy"))
		f.emit(t, parent, runevent.NewTextMessageEnd("m1"))
		f.cut(t, parent)
		f.endExec(t, parent, execdomain.Outcome{Status: execdomain.Completed})

		full := parseSSE(t, f.get(t, "/branches/b1/events", "o1", "").Body)
		var resID string
		for _, fr := range full {
			if fr.typ() == "TOOL_CALL_RESULT" {
				resID = fr.id
			}
		}
		if resID == "" {
			t.Fatalf("missing TOOL_CALL_RESULT id in %+v", full)
		}
		resumed := parseSSE(t, f.get(t, "/branches/b1/events", "o1", resID).Body)
		for _, fr := range resumed {
			if fr.typ() == "CUSTOM" && fr.name() == "tool_progress" {
				t.Fatalf("silent warmup leaked tool_progress: %+v", resumed)
			}
		}
	})

	t.Run("discard and takeover reset active progress followers", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r-disc", "k-disc", agentdomain.ModeAgent, "", "")
		f.emit(t, se, runevent.NewToolCallStart("c1", toolsdomain.ToolCopy, "m1"))
		resetEv, _ := runevent.NewCustom(runevent.RoundResetName, map[string]any{"message_id": "m1"})
		f.emit(t, se, resetEv)
		f.emit(t, se, runevent.NewTextMessageStart("m2"))
		f.emit(t, se, runevent.NewTextMessageContent("m2", "retried"))
		f.emit(t, se, runevent.NewTextMessageEnd("m2"))
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

		frames := parseSSE(t, f.get(t, "/branches/b1/events", "o1", "").Body)
		var sawDiscard, sawRetried bool
		for _, fr := range frames {
			if fr.typ() == "CUSTOM" && fr.name() == sse.RoundDiscardName {
				sawDiscard = true
			}
			if fr.typ() == "TEXT_MESSAGE_CONTENT" && fr.ev["delta"] == "retried" {
				sawRetried = true
			}
		}
		if !sawDiscard || !sawRetried {
			t.Fatalf("sawDiscard=%v sawRetried=%v frames=%+v", sawDiscard, sawRetried, frames)
		}
	})
}

func TestHeadBeforeWriteAndZeroCursorResume(t *testing.T) {
	t.Parallel()
	t.Run("purged stream returns 404 before 200 with or without run param", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r-purged", "k-purged", agentdomain.ModeAgent, "", "")
		f.emit(t, se, runevent.NewTextMessageStart("m1"))
		f.emit(t, se, runevent.NewTextMessageEnd("m1"))
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
		f.releaseLease(t, se)

		purged, err := f.exec.PurgeEnded(context.Background(), f.clk.Now().Add(execdomain.StreamTTL+time.Hour), 100)
		if err != nil || purged.Streams != 1 {
			t.Fatalf("PurgeEnded = %+v, %v; want 1 purged stream", purged, err)
		}
		for _, path := range []string{"/branches/b1/events", "/branches/b1/events?run=r-purged"} {
			rec := f.get(t, path, "o1", "")
			if rec.Code != http.StatusNotFound {
				t.Fatalf("GET %s = %d %s, want 404", path, rec.Code, rec.Body.String())
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Fatalf("GET %s Content-Type = %q, want application/json (404 before 200)", path, ct)
			}
		}
	})

	t.Run("branch resume without cursor on active run emits Resumed liveCursor and replay_end", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r-active", "k-active", agentdomain.ModeAgent, "", "")
		f.emit(t, se, runevent.NewTextMessageStart("m1"))
		f.emit(t, se, runevent.NewTextMessageContent("m1", "backlog"))
		f.cut(t, se)

		nw := newNotifyWriter()
		done := make(chan struct{})
		go func() {
			defer close(done)
			req := httptest.NewRequest("GET", "/branches/b1/events", nil).WithContext(
				identity.WithPrincipal(context.Background(), kernel.Principal{Owner: "o1"}),
			)
			f.handler.ServeHTTP(nw, req)
		}()
		nw.waitFor(t, `"replay_end"`)

		f.emit(t, se, runevent.NewTextMessageContent("m1", " live"))
		f.emit(t, se, runevent.NewTextMessageEnd("m1"))
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
		<-done

		frames := parseSSE(t, strings.NewReader(nw.body()))
		if len(frames) < 5 {
			t.Fatalf("frames = %+v", frames)
		}
		start := frames[0].ev
		if start["type"] != "RUN_STARTED" || start["resumeCursor"] != "0.0" || start["liveCursor"] == nil || start["liveCursor"] == "" {
			t.Fatalf("RUN_STARTED = %+v, want resumeCursor=0.0 and non-empty liveCursor", start)
		}
		var order []string
		for _, fr := range frames[1:] {
			if fr.typ() == "CUSTOM" {
				order = append(order, "CUSTOM:"+fr.name())
			} else if fr.typ() == "TEXT_MESSAGE_CONTENT" {
				order = append(order, "DELTA:"+fr.ev["delta"].(string))
			} else {
				order = append(order, fr.typ())
			}
		}
		got := strings.Join(order, ",")
		want := "TEXT_MESSAGE_START,DELTA:backlog,CUSTOM:replay_end,DELTA: live,TEXT_MESSAGE_END,RUN_FINISHED"
		if got != want {
			t.Fatalf("active zero-cursor resume order = %s\nwant %s", got, want)
		}
	})

	t.Run("completed empty sealed run 404s on branch resume but replays on fresh ?run= open", func(t *testing.T) {
		f := newFixture(t)
		seEmpty := f.startRun(t, "o1", "t1", "b1", "r-empty", "k-empty", agentdomain.ModeAgent, "", "")
		f.endExec(t, seEmpty, execdomain.Outcome{Status: execdomain.Completed})

		// Branch resume (runID == "", no cursor) on completed empty/sealed run -> 404.
		res404 := f.get(t, "/branches/b1/events", "o1", "")
		if res404.Code != http.StatusNotFound {
			t.Fatalf("branch resume on empty sealed = %d %s, want 404", res404.Code, res404.Body.String())
		}
		// Fresh Step-2 open (?run=r-empty, no cursor) -> 200 with RUN_STARTED + RUN_FINISHED, no replay_end.
		freshEmpty := f.get(t, "/branches/b1/events?run=r-empty", "o1", "")
		if freshEmpty.Code != http.StatusOK {
			t.Fatalf("fresh ?run= on empty sealed = %d %s, want 200", freshEmpty.Code, freshEmpty.Body.String())
		}
		emptyFrames := parseSSE(t, freshEmpty.Body)
		if len(emptyFrames) != 2 || emptyFrames[0].typ() != "RUN_STARTED" || emptyFrames[1].typ() != "RUN_FINISHED" {
			t.Fatalf("fresh empty sealed frames = %+v, want [RUN_STARTED, RUN_FINISHED]", emptyFrames)
		}
		if emptyFrames[0].ev["resumeCursor"] != nil || emptyFrames[0].ev["liveCursor"] != nil {
			t.Fatalf("fresh RUN_STARTED carried resume metadata: %+v", emptyFrames[0].ev)
		}

		// Fresh Step-2 open (?run=r-full) on a fast-completed run with events replays events + terminal without replay_end.
		seFull := f.startRun(t, "o1", "t2", "b2", "r-full", "k-full", agentdomain.ModeAgent, "", "")
		f.emit(t, seFull, runevent.NewTextMessageStart("m2"))
		f.emit(t, seFull, runevent.NewTextMessageContent("m2", "fast"))
		f.emit(t, seFull, runevent.NewTextMessageEnd("m2"))
		f.cut(t, seFull)
		f.endExec(t, seFull, execdomain.Outcome{Status: execdomain.Completed})

		freshFull := f.get(t, "/branches/b2/events?run=r-full", "o1", "")
		if freshFull.Code != http.StatusOK {
			t.Fatalf("fresh ?run= on completed run = %d %s, want 200", freshFull.Code, freshFull.Body.String())
		}
		fullFrames := parseSSE(t, freshFull.Body)
		if fullFrames[0].ev["resumeCursor"] != nil || fullFrames[0].ev["liveCursor"] != nil {
			t.Fatalf("fresh completed RUN_STARTED carried resume metadata: %+v", fullFrames[0].ev)
		}
		for _, fr := range fullFrames {
			if fr.typ() == "CUSTOM" && fr.name() == sse.ReplayEndName {
				t.Fatalf("fresh ?run= stream should not emit replay_end: %+v", fullFrames)
			}
		}
		if fullFrames[len(fullFrames)-1].typ() != "RUN_FINISHED" {
			t.Fatalf("fresh completed terminal = %+v, want RUN_FINISHED", fullFrames[len(fullFrames)-1])
		}
	})
}

func TestSyntheticToolCallEndDoesNotAdvanceCursor(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r-tool", "k-tool", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewToolCallStart("m1", "tc1", "search"))
	// Emit ToolCallResult directly without a prior ToolCallEnd chunk so the
	// encoder synthesizes TOOL_CALL_END ahead of TOOL_CALL_RESULT.
	f.emit(t, se, runevent.NewToolCallResult("m1", "tc1", `{"ok":true}`))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	rec := f.get(t, "/branches/b1/events?run=r-tool", "o1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("stream = %d %s", rec.Code, rec.Body.String())
	}
	frames := parseSSE(t, rec.Body)
	var startID, endID, resultID string
	for _, fr := range frames {
		switch fr.typ() {
		case "TOOL_CALL_START":
			startID = fr.id
		case "TOOL_CALL_END":
			endID = fr.id
		case "TOOL_CALL_RESULT":
			resultID = fr.id
		}
	}
	if startID == "" || resultID == "" {
		t.Fatalf("missing ids: start=%q result=%q frames=%+v", startID, resultID, frames)
	}
	if endID != "" {
		t.Fatalf("synthetic TOOL_CALL_END carried SSE id %q, want empty so reconnect cannot skip TOOL_CALL_RESULT", endID)
	}

	// Reconnecting with the last cursor before the synthetic TOOL_CALL_END
	// (startID) must still deliver TOOL_CALL_RESULT.
	res := f.get(t, "/branches/b1/events", "o1", startID)
	if res.Code != http.StatusOK {
		t.Fatalf("reconnect = %d %s", res.Code, res.Body.String())
	}
	var sawResult bool
	for _, fr := range parseSSE(t, res.Body) {
		if fr.typ() == "TOOL_CALL_RESULT" && fr.id == resultID {
			sawResult = true
		}
	}
	if !sawResult {
		t.Fatalf("reconnect from %q missed TOOL_CALL_RESULT", startID)
	}
}

func TestPreStreamErrorsUseUnifiedEnvelope(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	cases := []struct {
		name     string
		path     string
		owner    string
		cursor   string
		wantHTTP int
		wantCode string
	}{
		{"unauthenticated", "/branches/b1/events", "", "", http.StatusUnauthorized, "unauthorized"},
		{"invalid cursor", "/branches/b1/events", "o1", "bad-cursor", http.StatusBadRequest, "bad_request"},
		{"invalid profile", "/branches/b1/events?profile=99", "o1", "", http.StatusBadRequest, "bad_request"},
		{"missing run", "/branches/b-missing/events", "o1", "", http.StatusNotFound, "not_found"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := f.get(t, tc.path, tc.owner, tc.cursor)
			if rec.Code != tc.wantHTTP {
				t.Fatalf("status = %d, want %d (%s)", rec.Code, tc.wantHTTP, rec.Body)
			}
			if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
				t.Fatalf("Content-Type = %q, want application/json", ct)
			}
			var body struct {
				Error   string `json:"error"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode %s: %v", rec.Body, err)
			}
			if body.Error != tc.wantCode || strings.TrimSpace(body.Message) == "" {
				t.Fatalf("body = %+v, want error=%q with non-empty message", body, tc.wantCode)
			}
		})
	}
}

func TestProfile3ToolCallStartPrecedesToolProgressLiveAndSilentReplay(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		silentReplay bool
	}{
		{"live stream", false},
		{"silent replay exit", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			parent := f.startRun(t, "o1", "t1", "b1", "r-p3", "k-p3", agentdomain.ModeAgent, "", "")
			ctx := context.Background()

			var started *execdomain.Execution
			if err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
				itemID, _, werr := f.work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
					Kind: "test.child", Key: workdomain.DedupeKey("child-p3-" + tc.name), Payload: []byte("{}"),
				})
				if werr != nil {
					return werr
				}
				var serr error
				started, _, serr = f.exec.StartIn(ctx, f.exec.Unit(tx), execapp.StartCmd{
					ID: "child-p3", Kind: execdomain.KindRun, Delivery: execdomain.Foreground, Work: itemID,
					Owner: "o1", Branch: "b-sub", RootRun: "r-p3", Parent: parent.execID,
					Label: execdomain.Label{Tool: runapp.AgentTool, Call: "call-sub"},
				})
				return serr
			}); err != nil {
				t.Fatal(err)
			}
			sub := f.openAttempt(t, "r-p3", "child-p3", started.FenceKey(), 1, "")

			// Emit parent TOOL_CALL_START and flush to durable log.
			f.emit(t, parent, runevent.NewToolCallStart("call-sub", runapp.AgentTool, "pm1"))
			f.cut(t, parent)

			var cursor string
			if tc.silentReplay {
				// Resume right after TOOL_CALL_START so TOOL_CALL_START is in the silent prefix
				// and must be restated & flushed before background tool_progress emits.
				head, err := f.exec.Head(ctx, kernel.Principal{Owner: "o1"}, parent.execID)
				if err != nil {
					t.Fatal(err)
				}
				cursor = sse.FormatCursor(kernel.Cursor{Gen: head.Gen, Offset: head.Tail})
			}

			nw := newNotifyWriter()
			done := make(chan struct{})
			go func() {
				defer close(done)
				req := httptest.NewRequest("GET", "/branches/b1/events?profile=3", nil).WithContext(
					identity.WithPrincipal(context.Background(), kernel.Principal{Owner: "o1"}),
				)
				if cursor != "" {
					req.Header.Set("Last-Event-ID", cursor)
				}
				f.handler.ServeHTTP(nw, req)
			}()

			// Wait until TOOL_CALL_START (direct or restated on silent-replay exit) is flushed.
			nw.waitFor(t, `"TOOL_CALL_START"`)

			// Emit sub-agent round completion so real progress goroutine emits tool_progress.
			f.emit(t, sub, runevent.NewTextMessageStart("sm1"))
			f.emit(t, sub, runevent.NewTextMessageEnd("sm1"))
			f.cut(t, sub)
			nw.waitFor(t, `"round":1`)

			f.endExec(t, sub, execdomain.Outcome{Status: execdomain.Completed})
			f.emit(t, parent, runevent.NewToolCallResult("pr1", "call-sub", "done"))
			f.cut(t, parent)
			f.endExec(t, parent, execdomain.Outcome{Status: execdomain.Completed})
			<-done

			frames := parseSSE(t, strings.NewReader(nw.body()))
			startIdx, progIdx := -1, -1
			for i, fr := range frames {
				if fr.typ() == "TOOL_CALL_START" && fr.ev["toolCallId"] == "call-sub" && startIdx < 0 {
					startIdx = i
				}
				if fr.typ() == "CUSTOM" && fr.name() == "mochy.tool_progress" && progIdx < 0 {
					progIdx = i
				}
			}
			if startIdx < 0 || progIdx < 0 {
				t.Fatalf("missing frames: startIdx=%d progIdx=%d frames=%+v", startIdx, progIdx, frames)
			}
			if startIdx >= progIdx {
				t.Fatalf("TOOL_CALL_START (idx=%d) did not precede tool_progress (idx=%d): frames=%+v", startIdx, progIdx, frames)
			}
		})
	}
}
