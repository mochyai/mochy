package loop_test

import (
	"context"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	modelapp "github.com/mochyai/mochy/internal/model/app"

	"github.com/cloudwego/eino/schema"

	"github.com/mochyai/mochy/internal/execenv"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/obs"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/tool"
	"github.com/mochyai/mochy/internal/toolrt"
)

type toolFunc func(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error)

// harness is one branch on a real store (mem) with fake tools and model.
type harness struct {
	t         *testing.T
	mem       *mem
	model     *fakeModel
	snaps     []wire.ToolSnapshot
	allSnaps  map[string]wire.ToolSnapshot
	traits    map[string]tool.Traits
	allTraits map[string]tool.Traits
	run       map[string]toolFunc
	ids       atomic.Int64

	mu         sync.Mutex
	execs      []string
	aborted    []kernel.ExecID
	worldCalls int
	worldErr   error
	selectFn   func(kernel.OwnerID, tool.Selection) ([]wire.ToolSnapshot, map[string]tool.Traits)
	ports      func(*app.Ports)
	// db wraps the store the loop writes through, to fail or observe its
	// Txs.
	db              func(store.Transactor) store.Transactor
	epochContrib    []app.EpochContributor
	runScopeContrib []app.RunScopeContributor
	rebake          domain.RebakePolicy
	onPrefixDrift   func(app.PrefixDrift)
	catalog         app.LiveCatalog
	cloudSpace      app.CloudSpace
	system          string
	clock           kernel.Clock
	// log, when set, receives the driver's log; the default logger otherwise.
	log *slog.Logger
	// spec, when set, adjusts each attempt's spec.
	spec func(*app.AttemptSpec)
	// batches is the send-now registry the driver reads; its own when nil.
	batches *app.Batches
	// models, when set, is wired into Stores.Models for atomic RouteState tests.
	models *modelapp.Router
	// bindErr, when set, is returned from Bind.
	bindErr error
	// linksImages is the bound model's LinksImages.
	linksImages bool
	// bindFn, when set, overrides Bind.
	bindFn func(context.Context, modelapp.CallSpec) (modelapp.Bound, error)
	// tracer, when set, is wired into Driver Options.Tracer.
	tracer *obs.Tracer
	// metrics, when set, is wired into Driver Options.Metrics.
	metrics *obs.Metrics
}

// harnessFactory builds the harness of one engine's leg of harnesses.
type harnessFactory func(t *testing.T, turns ...turn) *harness

// harnesses runs fn on the single engine selected by matrix.FreshOne (PG when
// TEST_DATABASE_DSN is set, SQLite otherwise), supplying a factory that opens
// a fresh store per call tied to the caller's t.
func harnesses(t *testing.T, fn func(*testing.T, harnessFactory)) {
	t.Helper()
	matrix.FreshOne(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		fn(t, func(t *testing.T, turns ...turn) *harness { return newHarnessOn(t, fresh(t), turns...) })
	})
}

// harnessesBoth runs fn on both SQLite and PG, with the factory of each
// engine's harness, for tests covering engine-sensitive concurrency,
// transaction rollback/retry, wakeup, or NUL/text rules.
func harnessesBoth(t *testing.T, fn func(*testing.T, harnessFactory)) {
	t.Helper()
	matrix.Fresh(t, migrations, func(t *testing.T, fresh func(*testing.T) store.DB) {
		fn(t, func(t *testing.T, turns ...turn) *harness { return newHarnessOn(t, fresh(t), turns...) })
	})
}

// newMemHarness is a harness on a fresh store of the engine the test run
// selects, for the cases that cannot take both matrix legs.
func newMemHarness(t *testing.T, turns ...turn) *harness {
	return harnessOnMem(t, newMem(t), turns...)
}

func newHarnessOn(t *testing.T, db store.DB, turns ...turn) *harness {
	return harnessOnMem(t, newMemOn(t, db), turns...)
}

// harnessOnMem drives turns on a clock that stands still, so no thought
// takes time: on the wall clock a loaded host times one and sends a
// reasoning_duration the event order tests do not expect. The thinking
// time tests set a clock of their own.
func harnessOnMem(t *testing.T, m *mem, turns ...turn) *harness {
	h := &harness{t: t, mem: m, model: &fakeModel{turns: turns},
		allSnaps:  map[string]wire.ToolSnapshot{},
		traits:    map[string]tool.Traits{},
		allTraits: map[string]tool.Traits{},
		run:       map[string]toolFunc{}, clock: logicalclock.New(time.Unix(1000, 0))}
	h.mem.Seed(msg.Node{ID: "u0", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("hello")})
	return h
}

func (h *harness) tool(name string, tr tool.Traits, fn toolFunc) {
	h.toolWithDesc(name, name, tr, fn)
}

func (h *harness) toolWithDesc(name, desc string, tr tool.Traits, fn toolFunc) {
	h.t.Helper()
	if tr.ConcurrentSafe == tool.Unset {
		h.t.Fatalf("tool %s registered without ConcurrentSafe", name)
	}
	snap, err := toolrt.SnapshotOf(&schema.ToolInfo{Name: name, Desc: desc}, tr.CompatVersion)
	if err != nil {
		h.t.Fatalf("SnapshotOf(%s): %v", name, err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if idx := slices.IndexFunc(h.snaps, func(s wire.ToolSnapshot) bool { return s.Name == name }); idx >= 0 {
		h.snaps[idx] = snap
	} else {
		h.snaps = append(h.snaps, snap)
	}
	h.allSnaps[name] = snap
	h.traits[name] = tr
	h.allTraits[name] = tr
	h.run[name] = fn
}

func (h *harness) removeTool(name string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.snaps = slices.DeleteFunc(h.snaps, func(s wire.ToolSnapshot) bool { return s.Name == name })
	delete(h.traits, name)
}

func reply(text string) toolFunc {
	return func(context.Context, toolrt.Invocation) (toolrt.Outcome, error) {
		return toolrt.Outcome{Result: &schema.ToolResult{Parts: []schema.ToolOutputPart{{Type: schema.ToolPartTypeText, Text: text}}}}, nil
	}
}

func (h *harness) exec(ctx context.Context, inv toolrt.Invocation) (toolrt.Outcome, error) {
	h.mu.Lock()
	h.execs = append(h.execs, inv.Name)
	fn := h.run[inv.Name]
	h.mu.Unlock()
	return fn(ctx, inv)
}

func (h *harness) execCount(name string) int {
	h.mu.Lock()
	defer h.mu.Unlock()
	n := 0
	for _, e := range h.execs {
		if e == name {
			n++
		}
	}
	return n
}

func (h *harness) Select(owner kernel.OwnerID, sel tool.Selection) ([]wire.ToolSnapshot, map[string]tool.Traits) {
	h.mu.Lock()
	fn := h.selectFn
	if fn == nil {
		snaps := slices.Clone(h.snaps)
		traits := maps.Clone(h.traits)
		h.mu.Unlock()
		return snaps, traits
	}
	h.mu.Unlock()
	return fn(owner, sel)
}

func (h *harness) Snapshot(name string) (wire.ToolSnapshot, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	snap, ok := h.allSnaps[name]
	return snap, ok
}

func (h *harness) Traits(name string) (tool.Traits, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	tr, ok := h.allTraits[name]
	return tr, ok
}

func (h *harness) AbortDetached(exec kernel.ExecID) {
	h.mu.Lock()
	h.aborted = append(h.aborted, exec)
	h.mu.Unlock()
}

func (h *harness) abortedExecs() []kernel.ExecID {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]kernel.ExecID(nil), h.aborted...)
}

func (h *harness) Do(context.Context, kernel.BranchID) (execenv.World, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.worldCalls++
	return nil, h.worldErr
}

func (h *harness) worldResolves() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.worldCalls
}

func (h *harness) Bind(ctx context.Context, spec modelapp.CallSpec) (modelapp.Bound, error) {
	if h.bindFn != nil {
		return h.bindFn(ctx, spec)
	}
	if h.bindErr != nil {
		return modelapp.Bound{}, h.bindErr
	}
	return modelapp.Bound{
		Model:          h.model,
		TakeSalvage:    h.model.takeSalvage,
		TakeRouteClear: h.model.takeRouteClear,
		LinksImages:    h.linksImages,
	}, nil
}

// stores are the loop's stores, its Tx opener wrapped when the test set db.
func (h *harness) stores() app.Stores {
	s := h.mem.stores()
	if h.models != nil {
		s.Models = h.models
	}
	if h.db != nil {
		s.Tx = h.db(s.Tx)
	}
	return s
}

func (h *harness) driver() *app.Driver {
	p := app.Ports{History: h.mem.d.Stores.Conversation, Inputs: h.mem.d.Stores.Inbox, Settlements: h.mem, Tools: h, Worlds: h,
		Execs: execapp.NewToolExecs(h.mem.d.Exec), Models: h, Attachments: h.mem, DB: h.mem.d.DB,
		Catalog: h.catalog, CloudSpace: h.cloudSpace}
	if h.ports != nil {
		h.ports(&p)
	}
	onDrift := h.onPrefixDrift
	if onDrift == nil {
		onDrift = func(pd app.PrefixDrift) {
			h.t.Errorf("unexpected Layer-1 prefix drift in run %s: %+v", pd.Run, pd.Check)
		}
	}
	next := func() kernel.NodeID { return kernel.NodeID(fmt.Sprintf("n%d", h.ids.Add(1))) }
	return app.NewDriver(p, h.stores(), h.exec, app.Options{NewNodeID: next, Clock: h.clock, Registry: h.mem.d.Registry,
		Batches: h.batches, EpochContributors: h.epochContrib, RunScopeContributors: h.runScopeContrib,
		RebakePolicy: h.rebake, OnPrefixDrift: onDrift, Log: h.log,
		Tracer: h.tracer, Metrics: h.metrics})
}

// drive runs one attempt under a new gen of the branch lease.
func (h *harness) drive(ctx context.Context, canceled bool) (app.DriveResult, error) {
	return h.driveRun(ctx, "r1", canceled)
}

// driveAsync starts drive in the background; wait returns its result.
func (h *harness) driveAsync(ctx context.Context) (wait func() (app.DriveResult, error)) {
	type result struct {
		res app.DriveResult
		err error
	}
	done := make(chan result, 1)
	go func() {
		res, err := h.drive(ctx, false)
		done <- result{res, err}
	}()
	return func() (app.DriveResult, error) {
		r := <-done
		return r.res, r.err
	}
}

// driveRun runs one attempt of run under a new gen of the branch lease.
func (h *harness) driveRun(ctx context.Context, run kernel.RunID, canceled bool) (app.DriveResult, error) {
	exec := kernel.ExecID("rx" + strings.TrimPrefix(string(run), "r"))
	h.mem.useRun(exec, run, run)
	spec := app.AttemptSpec{Run: run, Exec: exec, Owner: "o1", Tree: "t1", Branch: "b1",
		RootRun: run, RootBranch: "b1", Lease: h.mem.TakeLease(), Canceled: canceled, Config: app.AttemptConfig{Instructions: h.system}}
	if h.spec != nil {
		h.spec(&spec)
	}
	return h.driver().Drive(ctx, app.DriveInput{Spec: spec})
}

func (h *harness) mustDrive(want app.DriveKind) app.DriveResult {
	h.t.Helper()
	res, err := h.drive(h.t.Context(), false)
	if err != nil {
		h.t.Fatalf("Drive: %v", err)
	}
	if res.Kind != want {
		h.t.Fatalf("Drive kind = %s (outcome %+v), want %s", res.Kind, res.Outcome, want)
	}
	return res
}

// results lists the TOOL_CALL_RESULT contents a follower reads now.
func (h *harness) results() []string {
	var out []string
	for _, c := range h.mem.Chunks() {
		if c.Event.Type == runevent.ToolCallResult {
			out = append(out, c.Event.Content)
		}
	}
	return out
}

// roles lists the committed path as role:text pairs.
func (h *harness) roles() []string {
	var out []string
	for _, n := range h.mem.Nodes() {
		out = append(out, string(n.Msg.Role)+":"+n.Msg.Content)
	}
	return out
}
