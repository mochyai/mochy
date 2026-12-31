package data_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"path"
	"path/filepath"
	"testing"
	"time"

	convapp "github.com/mochyai/mochy/internal/conversation/app"
	convdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app/localroot"
	"github.com/mochyai/mochy/internal/memory/app"
	memorydata "github.com/mochyai/mochy/internal/memory/data"
	"github.com/mochyai/mochy/internal/memory/domain"
	memoryworker "github.com/mochyai/mochy/internal/memory/worker"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdata "github.com/mochyai/mochy/internal/work/data"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

// fx is one memory service on db with an in-memory memory root per owner, the
// real work store, conversation store, and a logical clock. Tests that also
// need run or model services build their own Deps from f.deps().
type fx struct {
	t      *testing.T
	db     store.DB
	clock  *logicalclock.Clock
	conv   *convdata.Store
	cs     *convapp.Service
	clouds *clouds
	cloud  *cloud // the owner's files in clouds
	work   *workdata.Store
	queue  *workapp.Queue
	reg    *workapp.Registry
	svc    *app.Service
	cfg    domain.Config
	owner  kernel.OwnerID
}

var start = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// newFx is a memory service with memory on for the deployment; edit adjusts
// its config.
func newFx(t *testing.T, db store.DB, edit ...func(*domain.Config)) *fx {
	return newFxWith(t, db, func(d app.Deps) app.Deps { return d }, edit...)
}

// newFxWith is newFx with deps adjusted by with before the service is built.
func newFxWith(t *testing.T, db store.DB, with func(app.Deps) app.Deps, edit ...func(*domain.Config)) *fx {
	t.Helper()
	cfg := domain.DefaultConfig()
	cfg.Enabled = true
	for _, e := range edit {
		e(&cfg)
	}
	f := &fx{t: t, db: db, clock: logicalclock.New(start), clouds: newClouds(), reg: workapp.NewRegistry(), cfg: cfg,
		owner: kernel.OwnerID("o-" + uniq())}
	f.clouds.attach(db, memorydata.Binder(db))
	f.cloud = f.clouds.of(f.owner)
	f.work = workdata.New(db, workdata.Options{Kinds: f.reg.Spec})
	f.queue = workapp.NewQueue(f.work, f.clock)
	f.svc = app.New(cfg, with(f.deps()))
	for _, k := range memoryworker.Kinds(f.svc) {
		must(t, "register kind", f.reg.Register(k))
	}
	for k, h := range memoryworker.Terminal(f.svc) {
		f.work.RegisterTerminal(k, h)
	}
	f.work.Seal()
	return f
}

// peer is a second owner on f's store, service, work queue, clock and cloud
// spaces: what f and its peer see apart is apart only by owner.
func (f *fx) peer() *fx {
	p := *f
	p.owner = kernel.OwnerID("o-" + uniq())
	p.cloud = f.clouds.of(p.owner)
	return &p
}

// deps are the service's dependencies this fixture provides.
func (f *fx) deps() app.Deps {
	return app.Deps{DB: f.db, Bind: memorydata.Binder(f.db), BindRead: memorydata.ReadBinder(f.db), Work: f.queue, Tree: f.clouds, Clock: f.clock}
}

// newFxWithConv is newFxWith with d.Conv wired to the fixture's real
// conversation store so settlement tests can seed hidden branch ledgers.
func newFxWithConv(t *testing.T, db store.DB, with func(app.Deps) app.Deps, edit ...func(*domain.Config)) *fx {
	t.Helper()
	conv := convdata.New(db, wire.NewRegistry())
	cs := convapp.NewService(conv.Bind, conv)
	f := newFxWith(t, db, func(d app.Deps) app.Deps {
		d.Conv = cs
		if with != nil {
			d = with(d)
		}
		return d
	}, edit...)
	f.conv, f.cs = conv, cs
	return f
}

// seedHiddenBranch creates a hidden maintenance branch in f.conv and appends
// entries so OnRunEnded can inspect a real tool-call/result ledger.
func (f *fx) seedHiddenBranch(br kernel.BranchID, entries []wire.Entry) {
	f.t.Helper()
	ctx := f.ctx()
	held, release := f.db.Process().Hold(ctx, kernel.WriterKey(br))
	defer release()
	must(f.t, "seed hidden branch "+string(br), f.db.InTx(held, func(ctx context.Context, tx store.Tx) error {
		r := f.conv.Bind(tx, noopFacts{})
		if err := convapp.NewOpenRoot().Do(ctx, r, f.owner, kernel.TreeID("t-hid-"+string(br)), br, f.clock.Now()); err != nil {
			return err
		}
		if len(entries) == 0 {
			return nil
		}
		lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(br))
		if err != nil {
			return err
		}
		if _, _, err := convapp.NewAppendEntries().Do(ctx, r, br, 1, &lease, entries); err != nil {
			return err
		}
		return r.Leases().Release(ctx, lease)
	}))
}

func readSessionLedgerNodes(target kernel.BranchID, fromSeq, toSeq kernel.Seq) []wire.Entry {
	args, _ := json.Marshal(map[string]any{
		"session_id": string(target),
		"from_seq":   int64(fromSeq),
		"to_seq":     int64(toSeq),
	})
	res, _ := json.Marshal(map[string]any{
		"schemaVersion": 1,
		"page": map[string]any{
			"fromSeq": int64(fromSeq),
			"toSeq":   int64(toSeq),
			"hasMore": false,
		},
		"items": []any{},
	})
	return readSessionRawLedgerNodes(string(args), string(res))
}

func readSessionRawLedgerNodes(argsJSON, contentJSON string) []wire.Entry {
	callID := "c-rs-" + uniq()
	return []wire.Entry{
		wire.Node{
			ID:    kernel.NodeID("n-" + uniq()),
			Role:  wire.RoleAssistant,
			Parts: wire.Parts{wire.ToolCall{CallID: callID, Name: "ReadSession", Args: argsJSON}},
		},
		wire.Node{
			ID:    kernel.NodeID("n-" + uniq()),
			Role:  wire.RoleTool,
			Parts: wire.Parts{wire.ToolResult{CallID: callID, Name: "ReadSession", Status: wire.ToolOK, Content: contentJSON}},
		},
	}
}

func readFileLedgerNodes(root app.RootSpec, relPath string) []wire.Entry {
	var filePath string
	if root.Space == toolrt.PathSpaceWorld {
		filePath = filepath.Join(root.Prefix, filepath.FromSlash(relPath))
	} else {
		filePath = resourceuri.FormatSpace(path.Join(root.Prefix, relPath))
	}
	args, _ := json.Marshal(map[string]any{"file_path": filePath})
	callID := "c-rd-" + uniq()
	return []wire.Entry{
		wire.Node{
			ID:    kernel.NodeID("n-" + uniq()),
			Role:  wire.RoleAssistant,
			Parts: wire.Parts{wire.ToolCall{CallID: callID, Name: toolsdomain.ToolRead, Args: string(args)}},
		},
		wire.Node{
			ID:    kernel.NodeID("n-" + uniq()),
			Role:  wire.RoleTool,
			Parts: wire.Parts{wire.ToolResult{CallID: callID, Name: toolsdomain.ToolRead, Status: wire.ToolOK, Content: "1\tmanual summary"}},
		},
	}
}

func (f *fx) ctx() context.Context { return context.Background() }

// advance moves the clock by d.
func (f *fx) advance(d time.Duration) { f.clock.AdvanceTo(f.clock.Now().Add(d)) }

// enable turns the owner's memory switch on or off.
func (f *fx) enable(on bool) {
	f.t.Helper()
	_, err := app.NewSettingsService(f.db, memorydata.Binder(f.db)).Set(f.ctx(), kernel.Principal{Owner: f.owner}, &on, nil)
	must(f.t, "enable", err)
}

// inTx runs fn with memory's repos bound to one Tx.
func (f *fx) inTx(fn func(ctx context.Context, tx store.Tx, r app.Repos) error) {
	f.t.Helper()
	must(f.t, "tx", f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) error {
		return fn(ctx, tx, memorydata.Binder(f.db)(tx))
	}))
}

// state is the owner's default-scope memory_state row.
func (f *fx) state() domain.MemoryState {
	f.t.Helper()
	var st domain.MemoryState
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) (err error) {
		st, _, err = r.V2.GetState(f.owner, domain.DefaultScopeID)
		return err
	})
	return st
}

// live are the owner's live items of kind.
func (f *fx) live(kind workdomain.KindName) []workapp.LiveItem {
	f.t.Helper()
	var out []workapp.LiveItem
	must(f.t, "live", f.db.InTx(f.ctx(), func(ctx context.Context, tx store.Tx) (err error) {
		out, err = f.queue.LiveTx(ctx, tx, kind, string(f.owner))
		return err
	}))
	return out
}

// claim acquires one due item of kind of this owner; ok is false when none is due.
func (f *fx) claim(kind workdomain.KindName) (workapp.AttemptInput, bool) {
	f.t.Helper()
	r, err := f.work.Candidates(f.ctx(), []workdomain.KindName{kind}, f.clock.Now(), 100)
	must(f.t, "candidates", err)
	for _, v := range append(r.Takeovers, r.Due...) {
		it, _, err := f.work.Get(f.ctx(), workapp.RefID(v.ID))
		must(f.t, "get", err)
		if in, _ := app.ParseTask(it.Payload()); in.Owner != f.owner {
			continue
		}
		spec, _ := f.reg.Spec(kind)
		held, done := f.db.Process().Hold(f.ctx(), it.FenceKey())
		in, err := f.work.Acquire(held, v.ID, f.clock.Now(), spec)
		if err != nil {
			done()
			f.t.Fatalf("acquire %s: %v", kind, err)
		}
		f.t.Cleanup(done)
		in.Yield = make(chan struct{})
		return in, true
	}
	return workapp.AttemptInput{}, false
}

// run claims and runs one due item of kind and ends it with its outcome.
func (f *fx) run(kind workdomain.KindName) (workdomain.Outcome, bool) {
	f.t.Helper()
	in, ok := f.claim(kind)
	if !ok {
		return workdomain.Outcome{}, false
	}
	reg, _ := f.reg.Lookup(kind)
	out := reg.Handler.Handle(f.ctx(), in)
	spec, _ := f.reg.Spec(in.Kind)
	if _, err := f.work.End(f.ctx(), in.No, in.Lease, out, f.clock.Now(), spec); err != nil && !errors.Is(err, store.ErrLeaseLost) {
		f.t.Fatalf("end %s: %v", in.Kind, err)
	}
	return out, true
}

// putFile writes p in the owner's memory root, over whatever is there.
func (f *fx) putFile(p string, data []byte) {
	f.t.Helper()
	_, tok, err := f.clouds.Read(f.ctx(), f.owner, p)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		f.t.Fatal(err)
	}
	_, err = f.clouds.of(f.owner).writeTok(p, data, tok)
	must(f.t, "put "+p, err)
}

// putCard writes c at rel in the owner's memory root.
func (f *fx) putCard(rel string, c domain.Card) {
	f.t.Helper()
	raw, err := domain.FormatCard(c)
	must(f.t, "format card", err)
	f.putFile(rel, raw)
}

// file is the content of p in the owner's memory root; ok is false when absent.
func (f *fx) file(p string) (string, bool) {
	f.t.Helper()
	b, _, err := f.clouds.Read(f.ctx(), f.owner, p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", false
	}
	must(f.t, "read "+p, err)
	return string(b), true
}

// cardStatsOf looks up rel's stats row via ListCardStats.
func cardStatsOf(f *fx, rel string) (domain.CardStats, bool) {
	f.t.Helper()
	var (
		got   domain.CardStats
		found bool
	)
	f.inTx(func(_ context.Context, _ store.Tx, r app.Repos) error {
		list, err := r.V2.ListCardStats(f.owner, domain.DefaultScopeID)
		if err != nil {
			return err
		}
		for _, cs := range list {
			if cs.RelPath == rel {
				got, found = cs, true
				break
			}
		}
		return nil
	})
	return got, found
}

// refreshAll runs the durable KindRefresh handler for f's owner at the current
// epoch and fails the test if the outcome is not Succeeded.
func refreshAll(f *fx) {
	f.t.Helper()
	payload, err := json.Marshal(app.Task{Owner: f.owner, ScopeID: domain.DefaultScopeID, Epoch: f.state().ResetEpoch})
	must(f.t, "encode refresh", err)
	if out := f.svc.Refresh(f.ctx(), workapp.AttemptInput{Payload: payload}); out.Kind != workdomain.OutcomeSucceeded {
		f.t.Fatalf("Refresh outcome = %+v, want succeeded", out)
	}
}

func treeWrite(ctx context.Context, tr app.FileTree, o kernel.OwnerID, p string, data []byte, expected string, epoch ...int64) error {
	var ep int64
	if len(epoch) > 0 {
		ep = epoch[0]
	}
	_, err := tr.Write(ctx, o, p, data, expected, app.WriteFence{ScopeID: domain.DefaultScopeID, ExpectedEpoch: ep})
	return err
}

func treeDelete(ctx context.Context, tr app.FileTree, o kernel.OwnerID, p, expected string, epoch ...int64) error {
	var ep int64
	if len(epoch) > 0 {
		ep = epoch[0]
	}
	return tr.Delete(ctx, o, p, expected, app.WriteFence{ScopeID: domain.DefaultScopeID, ExpectedEpoch: ep})
}

// newTestLocalTree opens a LocalTree backed by localroot.Root over rootDir for
// testing desktop file-first memory behaviors with SQLite fencing.
func newTestLocalTree(t *testing.T, db store.DB, rootDir string) *memorydata.LocalTree {
	t.Helper()
	gate := app.NewLocalFenceGate(db, memorydata.ReadBinder(db))
	r, err := localroot.Open(rootDir, "", gate)
	must(t, "localroot.Open", err)
	t.Cleanup(func() { _ = r.Close() })
	return &memorydata.LocalTree{
		DB:    db,
		Bind:  memorydata.Binder(db),
		ReadB: memorydata.ReadBinder(db),
		RootH: r,
	}
}

// A fresh fixture writes nothing and has nothing due: the fixture itself is
// sound before scenarios build on it.
func TestFixtureStartsEmpty(t *testing.T) {
	t.Parallel()
	runMatrix(t, func(t *testing.T, db store.DB) {
		f := newFx(t, db)
		f.enable(true)
		if st := f.state(); st.ActiveRunID != "" || st.ResetEpoch != 0 {
			t.Fatalf("fresh state %+v", st)
		}
		if _, ok := f.run(app.KindMaintain); ok {
			t.Fatal("a maintain item is due on a fresh owner")
		}
		f.putCard(domain.GlobalCardsPrefix+"a.md", domain.Card{ID: "c-a", Title: "A", Summary: "a", Origin: domain.OriginBackground, UpdatedAt: start, Body: "a"})
		if got, ok := f.file(domain.GlobalCardsPrefix + "a.md"); !ok || got == "" {
			t.Fatal("card not written")
		}
	})
}
