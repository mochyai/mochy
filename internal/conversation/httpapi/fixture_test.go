package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

var baseTime = time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)

type allowAllReadDB struct{ store.DB }

func (allowAllReadDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	return fn(ctx, nil)
}

func allowAllBranches() *actapp.BranchAccess {
	return actapp.NewBranchAccess(allowAllReadDB{}, actapp.NewGetSessions(func(_ store.Snapshot, q actapp.SessionPage) ([]actapp.SessionEntry, error) {
		return []actapp.SessionEntry{{Tree: q.Tree, Branch: q.Branch}}, nil
	}))
}

type noopReclaims struct{}

func (noopReclaims) EnqueueTx(context.Context, store.Tx, workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	return "", true, nil
}

type noopFacts struct{}

func (noopFacts) Publish(context.Context, ...wire.Fact) error { return nil }

// hookBlobs wraps localfs.Store so tests can inject deterministic blob
// failures. A signed URL expires by clock, the server's, as a store that
// shares the server's time would sign it; localfs signs by the wall clock.
type hookBlobs struct {
	*localfs.Store
	clock     *logicalclock.Clock
	mu        sync.Mutex
	failPut   error
	failGet   map[string]error
	failSign  map[string]error
	getCount  map[string]int
	getOpts   map[string][]blob.GetOpts
	signCount map[string]int
	putCount  int
}

func (b *hookBlobs) Put(ctx context.Context, key string, r io.Reader, opts blob.PutOpts) (blob.Info, error) {
	b.mu.Lock()
	err := b.failPut
	b.putCount++
	b.mu.Unlock()
	if err != nil {
		return blob.Info{}, err
	}
	return b.Store.Put(ctx, key, r, opts)
}

func (b *hookBlobs) Get(ctx context.Context, key string, opts blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	b.mu.Lock()
	b.getCount[key]++
	if b.getOpts == nil {
		b.getOpts = map[string][]blob.GetOpts{}
	}
	b.getOpts[key] = append(b.getOpts[key], opts)
	err := b.failGet[key]
	b.mu.Unlock()
	if err != nil {
		return nil, blob.Info{}, err
	}
	return b.Store.Get(ctx, key, opts)
}

func (b *hookBlobs) SignedURL(ctx context.Context, key string, opts blob.SignOpts) (blob.Signed, error) {
	b.mu.Lock()
	if b.signCount == nil {
		b.signCount = map[string]int{}
	}
	b.signCount[key]++
	err := b.failSign[key]
	b.mu.Unlock()
	if err != nil {
		return blob.Signed{}, err
	}
	s, err := b.Store.SignedURL(ctx, key, opts)
	if err == nil {
		s.ExpiresAt = b.clock.Now().Add(opts.TTL)
	}
	return s, err
}

func (b *hookBlobs) totalSigns() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	total := 0
	for _, n := range b.signCount {
		total += n
	}
	return total
}

func (b *hookBlobs) puts() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.putCount
}

func (b *hookBlobs) gets(key string) int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.getCount[key]
}

func (b *hookBlobs) recordedGets(key string) []blob.GetOpts {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.getOpts[key])
}

func (b *hookBlobs) resetGets(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.getCount, key)
	delete(b.getOpts, key)
}

type convFixture struct {
	t     *testing.T
	db    store.DB
	clock *logicalclock.Clock
	st    *conversationdata.Store
	svc   *app.Service
	deps  app.Deps
	blobs *hookBlobs
	keys  *filesapp.Keys
	imp   *app.Import
	reg   *wire.Registry
	h     http.Handler
}

func runMatrix(t *testing.T, fn func(t *testing.T, db store.DB)) {
	t.Helper()
	matrix.Run(t, []store.Migrations{conversationdata.Migrations(), filesdata.Migrations()}, fn)
}

func newConvFixture(t *testing.T, db store.DB, publicURLs bool, perMinute int) *convFixture {
	t.Helper()
	lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = lfs.Close() })
	clk := logicalclock.New(baseTime)
	hb := &hookBlobs{Store: lfs, clock: clk, failGet: map[string]error{}, failSign: map[string]error{}, getCount: map[string]int{}, signCount: map[string]int{}}
	fcfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaims{}}
	keys := filesapp.NewKeys(db, fbind, hb, publicURLs, clk, fcfg)
	reg := wire.NewRegistry()
	st := conversationdata.New(db, reg)
	svc := app.NewService(st.Bind, st).WithFiles(keys.Refs(), false)
	deps := app.Deps{
		Tx:    db,
		Clock: clk,
		Bind:  func(tx store.Tx, _ app.FactSink) app.Repos { return st.Bind(tx, noopFacts{}) },
	}
	imp := app.NewImport(deps, db.Process(), perMinute)
	h := http.NewServeMux()
	httpapi.Register(h, svc, deps, httpapi.Config{
		Files:    keys,
		Imports:  imp,
		Registry: reg,
		Branches: allowAllBranches(),
		Clock:    clk,
		Log:      slog.New(slog.DiscardHandler),
	})
	return &convFixture{
		t: t, db: db, clock: clk, st: st, svc: svc, deps: deps,
		blobs: hb, keys: keys, imp: imp, reg: reg, h: h,
	}
}

func (f *convFixture) inTx(fn func(app.Repos) error) {
	f.t.Helper()
	if err := f.db.InTx(context.Background(), func(_ context.Context, tx store.Tx) error {
		return fn(f.st.Bind(tx, noopFacts{}))
	}); err != nil {
		f.t.Fatal(err)
	}
}

func (f *convFixture) openTree(owner kernel.OwnerID, tree kernel.TreeID, root kernel.BranchID) {
	f.t.Helper()
	f.inTx(func(r app.Repos) error {
		return app.NewOpenRoot().Do(context.Background(), r, owner, tree, root, f.clock.Now())
	})
}

func (f *convFixture) appendEntries(b kernel.BranchID, entries ...wire.Entry) []wire.Committed {
	f.t.Helper()
	ctx, done := f.db.Process().Hold(context.Background(), kernel.WriterKey(b))
	defer done()
	var committed []wire.Committed
	f.inTx(func(r app.Repos) error {
		lease, err := r.Leases().Acquire(ctx, kernel.WriterKey(b))
		if err != nil {
			return err
		}
		v, err := r.Branches().WriteView(ctx, b)
		if err != nil {
			return err
		}
		committed, _, err = app.NewAppendEntries().Do(ctx, r, b, v.Head, &lease, entries)
		if err != nil {
			return err
		}
		return r.Leases().Release(ctx, lease)
	})
	return committed
}

func (f *convFixture) fork(owner kernel.OwnerID, parent kernel.BranchID, at kernel.NodeID, child kernel.BranchID, kind wire.BranchKind) {
	f.t.Helper()
	f.inTx(func(r app.Repos) error {
		in := app.ForkInput{
			Owner: owner, Parent: parent, Kind: kind, Child: child, Run: "run-fork", Time: f.clock.Now(),
		}
		if at == "" {
			in.FromRoot = true
		} else {
			in.At = at
		}
		_, _, err := app.NewForkBranch().Do(context.Background(), r, in)
		return err
	})
}

func (f *convFixture) deleteBranch(owner kernel.OwnerID, b kernel.BranchID) {
	f.t.Helper()
	f.inTx(func(r app.Repos) error {
		site, err := app.LockDeleteIn(context.Background(), r, owner, b)
		if err != nil {
			return err
		}
		_, err = app.DeleteBranchIn(context.Background(), r, site, nil, f.clock.Now())
		return err
	})
}

func (f *convFixture) putImage(owner kernel.OwnerID, mime string, data []byte) string {
	f.t.Helper()
	key, err := f.keys.PutImage(context.Background(), owner, mime, bytes.NewReader(data))
	if err != nil {
		f.t.Fatal(err)
	}
	return key
}

func (f *convFixture) do(owner kernel.OwnerID, method, target, body string) *httptest.ResponseRecorder {
	f.t.Helper()
	req := httptest.NewRequest(method, target, strings.NewReader(body))
	if owner != "" {
		req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner}))
	}
	rec := httptest.NewRecorder()
	f.h.ServeHTTP(rec, req)
	return rec
}

func decodeBody[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("status=%d body=%q: %v", rec.Code, rec.Body.String(), err)
	}
	return out
}
