package httpapi_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	activitydata "github.com/mochyai/mochy/internal/activity/data"
	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/localfs"
	"github.com/mochyai/mochy/internal/conversation/app"
	conversationdata "github.com/mochyai/mochy/internal/conversation/data"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/conversation/httpapi"
	filesapp "github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	filesdomain "github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

type countingStoreDB struct {
	store.DB
	reads atomic.Int64
	txs   atomic.Int64
}

func (c *countingStoreDB) Read(ctx context.Context, fn func(context.Context, store.Snapshot) error) error {
	c.reads.Add(1)
	return c.DB.Read(ctx, fn)
}

func (c *countingStoreDB) InTx(ctx context.Context, fn func(context.Context, store.Tx) error, opts ...store.TxOption) error {
	c.txs.Add(1)
	return c.DB.InTx(ctx, fn, opts...)
}

type trackedSignBlobs struct {
	*localfs.Store
	clock    *logicalclock.Clock
	stats    atomic.Int64
	gets     atomic.Int64
	mu       sync.Mutex
	signOpts []blob.SignOpts
}

func (b *trackedSignBlobs) Stat(ctx context.Context, key string) (blob.Info, error) {
	b.stats.Add(1)
	return b.Store.Stat(ctx, key)
}

func (b *trackedSignBlobs) Get(ctx context.Context, key string, opts blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	b.gets.Add(1)
	return b.Store.Get(ctx, key, opts)
}

func (b *trackedSignBlobs) SignedURL(ctx context.Context, key string, opts blob.SignOpts) (blob.Signed, error) {
	b.mu.Lock()
	b.signOpts = append(b.signOpts, opts)
	b.mu.Unlock()
	s, err := b.Store.SignedURL(ctx, key, opts)
	if err == nil {
		s.ExpiresAt = b.clock.Now().Add(opts.TTL)
	}
	return s, err
}

func (b *trackedSignBlobs) resetCounts() {
	b.stats.Store(0)
	b.gets.Store(0)
	b.mu.Lock()
	b.signOpts = nil
	b.mu.Unlock()
}

func (b *trackedSignBlobs) signs() []blob.SignOpts {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([]blob.SignOpts, len(b.signOpts))
	copy(out, b.signOpts)
	return out
}

// TestBranchMessagesColdCacheMultiImageBatchSigning verifies that reading
// 12 cold-cache stored images on a branch (unpaged, paged, tree messages, and
// attachment resolve) takes 1 files DB read for batch signing (plus 1 for
// batched ref revocation) and 0 blob Stat/Get calls instead of N reads.
func TestBranchMessagesColdCacheMultiImageBatchSigning(t *testing.T) {
	t.Parallel()
	var meter storetest.Meter
	matrix.Run(t, []store.Migrations{conversationdata.Migrations(), filesdata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() }) // test cleanup
		clk := logicalclock.New(baseTime)
		tb := &trackedSignBlobs{Store: lfs, clock: clk}
		filesDB := &countingStoreDB{DB: db}
		fcfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaims{}}
		reg := wire.NewRegistry()
		st := conversationdata.New(db, reg)

		newMux := func() http.Handler {
			// Fresh DeploymentConfig + Keys guarantees a completely cold URL cache.
			coldCfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			keys := filesapp.NewKeys(filesDB, fbind, tb, true, clk, coldCfg)
			svc := app.NewService(st.Bind, st).WithFiles(keys.Refs(), false)
			deps := app.Deps{
				Tx:    db,
				Clock: clk,
				Bind:  func(tx store.Tx, _ app.FactSink) app.Repos { return svc.Bind(tx, noopFacts{}) },
			}
			mux := http.NewServeMux()
			httpapi.Register(mux, svc, deps, httpapi.Config{
				Files:    keys,
				Registry: reg,
				Branches: allowAllBranches(),
				Clock:    clk,
				Log:      slog.New(slog.DiscardHandler),
			})
			return mux
		}

		// Seed 12 distinct PNG images on branch b1 across 6 user messages, plus an
		// assistant message citing attachment:/u0/0..attachment:/u5/1.
		seedKeys := filesapp.NewKeys(db, fbind, tb, true, clk, fcfg)
		seedSvc := app.NewService(st.Bind, st).WithFiles(seedKeys.Refs(), false)
		pngBytes := makePNGBytes(t)
		const numImages = 12
		keys := make([]string, numImages)
		for i := range numImages {
			// Vary trailing comment byte so each upload has a distinct hash/object.
			imgData := append(append([]byte(nil), pngBytes...), byte(i))
			m, err := seedKeys.UploadDraft(ctx, filesapp.UploadRequest{
				Actor: filesdomain.Actor{Owner: "o1"}, Kind: filesapp.UploadImage,
				Filename: fmt.Sprintf("img-%02d.png", i), MediaType: "image/png", Data: imgData,
			}, fmt.Sprintf("batch-sign-%02d", i))
			if err != nil {
				t.Fatal(err)
			}
			keys[i] = m.Key
		}

		var entries []wire.Entry
		var refs []string
		for i := 0; i < numImages; i += 2 {
			nid := kernel.NodeID(fmt.Sprintf("u%d", i/2))
			entries = append(entries, wire.Node{
				ID: nid, Role: wire.RoleUser,
				Parts: wire.Parts{
					wire.Text{Text: fmt.Sprintf("pair %d", i/2)},
					wire.Image{Key: keys[i], Mime: "image/png", Size: int64(len(pngBytes) + 1)},
					wire.Image{Key: keys[i+1], Mime: "image/png", Size: int64(len(pngBytes) + 1)},
				},
			})
			refs = append(refs, fmt.Sprintf("attachment:/%s/0", nid), fmt.Sprintf("attachment:/%s/1", nid))
		}
		entries = append(entries, wire.Node{
			ID: "a1", Role: wire.RoleAssistant,
			Parts: wire.Parts{wire.Text{Text: "See " + strings.Join(refs, " ")}},
		})

		hctx, done := db.Process().Hold(ctx, kernel.WriterKey("b1"))
		defer done()
		if err := db.InTx(hctx, func(ctx context.Context, tx store.Tx) error {
			r := seedSvc.Bind(tx, noopFacts{})
			if err := app.NewOpenRoot().Do(ctx, r, "o1", "t1", "b1", clk.Now()); err != nil {
				return err
			}
			lease, err := r.Leases().Acquire(ctx, kernel.WriterKey("b1"))
			if err != nil {
				return err
			}
			v, err := r.Branches().WriteView(ctx, "b1")
			if err != nil {
				return err
			}
			if _, _, err := app.NewAppendEntries().Do(ctx, r, "b1", v.Head, &lease, entries); err != nil {
				return err
			}
			return r.Leases().Release(ctx, lease)
		}); err != nil {
			t.Fatal(err)
		}

		doWatched := func(h http.Handler, owner kernel.OwnerID, method, target, body string) (int, string, storetest.MeterCounts) {
			t.Helper()
			before := meter.Counts()
			req := httptest.NewRequest(method, target, strings.NewReader(body))
			if body != "" {
				req.Header.Set("Content-Type", "application/json")
			}
			req = req.WithContext(meter.Watch(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner})))
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			return rec.Code, rec.Body.String(), meter.Counts().Sub(before)
		}

		// 1. Cold-cache GET /branches/b1/messages (unpaged):
		//    exact 2 files DB reads (1 CheckRefsDeleted + 1 SignBatch), 0 Stat/Get.
		muxUnpaged := newMux()
		fUnpaged := &convFixture{t: t, h: muxUnpaged}
		filesDB.reads.Store(0)
		filesDB.txs.Store(0)
		tb.resetCounts()

		rec := fUnpaged.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("GET /branches/b1/messages = %d %s", rec.Code, rec.Body.String())
		}
		if got := filesDB.reads.Load(); got != 2 {
			t.Fatalf("cold-cache unpaged files DB reads = %d, want 2 (1 ref check + 1 batch sign)", got)
		}
		if got := filesDB.txs.Load(); got != 0 {
			t.Fatalf("cold-cache unpaged files DB write txs = %d, want 0", got)
		}
		if tb.stats.Load() != 0 || tb.gets.Load() != 0 {
			t.Fatalf("cold-cache blob stats=%d gets=%d, want 0/0", tb.stats.Load(), tb.gets.Load())
		}
		signs := tb.signs()
		if len(signs) != numImages {
			t.Fatalf("cold-cache SignedURL calls = %d, want %d", len(signs), numImages)
		}
		for i, so := range signs {
			if so.ContentType != "image/png" {
				t.Fatalf("sign[%d].ContentType = %q, want image/png", i, so.ContentType)
			}
		}

		// Warm-cache second GET on same handler: 1 files DB read (CheckRefsDeleted only) and 0 SignedURL calls.
		filesDB.reads.Store(0)
		tb.resetCounts()
		recWarm := fUnpaged.do("o1", http.MethodGet, "/branches/b1/messages", "")
		if recWarm.Code != http.StatusOK {
			t.Fatalf("warm GET /branches/b1/messages = %d %s", recWarm.Code, recWarm.Body.String())
		}
		if got := filesDB.reads.Load(); got != 1 {
			t.Fatalf("warm-cache files DB reads = %d, want 1 (ref check only)", got)
		}
		if len(tb.signs()) != 0 {
			t.Fatalf("warm-cache SignedURL calls = %d, want 0", len(tb.signs()))
		}

		// 2. Cold-cache GET /branches/b1/messages?limit=50 (paged window):
		muxPaged := newMux()
		fPaged := &convFixture{t: t, h: muxPaged}
		filesDB.reads.Store(0)
		tb.resetCounts()
		recPaged := fPaged.do("o1", http.MethodGet, "/branches/b1/messages?limit=50", "")
		if recPaged.Code != http.StatusOK {
			t.Fatalf("GET /branches/b1/messages?limit=50 = %d %s", recPaged.Code, recPaged.Body.String())
		}
		if got := filesDB.reads.Load(); got != 2 {
			t.Fatalf("cold-cache paged files DB reads = %d, want 2", got)
		}
		if tb.stats.Load() != 0 || tb.gets.Load() != 0 || len(tb.signs()) != numImages {
			t.Fatalf("cold-cache paged stats=%d gets=%d signs=%d", tb.stats.Load(), tb.gets.Load(), len(tb.signs()))
		}

		// 3. Cold-cache GET /trees/t1/messages:
		muxTree := newMux()
		fTree := &convFixture{t: t, h: muxTree}
		filesDB.reads.Store(0)
		tb.resetCounts()
		recTree := fTree.do("o1", http.MethodGet, "/trees/t1/messages", "")
		if recTree.Code != http.StatusOK {
			t.Fatalf("GET /trees/t1/messages = %d %s", recTree.Code, recTree.Body.String())
		}
		if got := filesDB.reads.Load(); got != 2 {
			t.Fatalf("cold-cache tree files DB reads = %d, want 2", got)
		}
		if tb.stats.Load() != 0 || tb.gets.Load() != 0 || len(tb.signs()) != numImages {
			t.Fatalf("cold-cache tree stats=%d gets=%d signs=%d", tb.stats.Load(), tb.gets.Load(), len(tb.signs()))
		}

		// 4. Cold-cache POST /branches/b1/attachments/resolve:
		//    exact 2 files DB reads (1 ResolveBranchAttachments + 1 SignBatch),
		//    and O(1) SQL statements: 12 refs across 6 nodes execute the exact
		//    same number of SQL statements as 1 ref on 1 node.
		muxResolve1 := newMux()
		oneBody, err := json.Marshal(map[string][]string{"refs": refs[:1]})
		if err != nil {
			t.Fatal(err)
		}
		code1, resp1, cost1 := doWatched(muxResolve1, "o1", http.MethodPost, "/branches/b1/attachments/resolve", string(oneBody))
		if code1 != http.StatusOK {
			t.Fatalf("resolve 1 ref = %d %s", code1, resp1)
		}

		muxResolve := newMux()
		filesDB.reads.Store(0)
		tb.resetCounts()
		body, err := json.Marshal(map[string][]string{"refs": refs})
		if err != nil {
			t.Fatal(err)
		}
		code12, resp12, cost12 := doWatched(muxResolve, "o1", http.MethodPost, "/branches/b1/attachments/resolve", string(body))
		if code12 != http.StatusOK {
			t.Fatalf("POST /branches/b1/attachments/resolve = %d %s", code12, resp12)
		}
		if got := filesDB.reads.Load(); got != 2 {
			t.Fatalf("cold-cache resolve files DB reads = %d, want 2 (1 resolve + 1 batch sign)", got)
		}
		if cost12.Statements != cost1.Statements {
			t.Fatalf("resolve SQL statements grew with ref/node count: 12 refs=%d vs 1 ref=%d", cost12.Statements, cost1.Statements)
		}
		if tb.stats.Load() != 0 || tb.gets.Load() != 0 || len(tb.signs()) != numImages {
			t.Fatalf("cold-cache resolve stats=%d gets=%d signs=%d", tb.stats.Load(), tb.gets.Load(), len(tb.signs()))
		}
		// Warm-cache repeat takes 1 files DB read (0 for signing) and 0 new SignedURL calls.
		filesDB.reads.Store(0)
		tb.resetCounts()
		codeWarm, respWarm, _ := doWatched(muxResolve, "o1", http.MethodPost, "/branches/b1/attachments/resolve", string(body))
		if codeWarm != http.StatusOK {
			t.Fatalf("warm POST /branches/b1/attachments/resolve = %d %s", codeWarm, respWarm)
		}
		if got := filesDB.reads.Load(); got != 1 || len(tb.signs()) != 0 {
			t.Fatalf("warm-cache resolve reads=%d signs=%d, want 1/0", got, len(tb.signs()))
		}
	}, matrix.Wrap(meter.Wrap))
}

// TestEntryReferencesBatchVisibilityAndTitles verifies that
// GET /cloud-space/entries/{id}/references across 12 distinct visible branches
// (plus hidden/foreign branches) takes O(1) DB reads: 1 activity read +
// 1 conversation titles read instead of 2M reads.
func TestEntryReferencesBatchVisibilityAndTitles(t *testing.T) {
	t.Parallel()
	var meter storetest.Meter
	matrix.Run(t, []store.Migrations{conversationdata.Migrations(), filesdata.Migrations(), activitydata.Migrations()}, func(t *testing.T, db store.DB) {
		ctx := t.Context()
		lfs, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/api/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = lfs.Close() }) // test cleanup
		clk := logicalclock.New(baseTime)
		fcfg, err := filesapp.DeploymentConfig(20<<20, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		fbind := filesapp.Binder{Rows: filesdata.Bind, Work: noopReclaims{}}
		space := filesapp.NewSpace(db, fbind, lfs, clk, fcfg, []byte("test-key-32-bytes-0123456789abcd"), 10*time.Minute)

		actDB := &countingStoreDB{DB: db}
		convDB := &countingStoreDB{DB: db}

		actStore := activitydata.New(actDB)
		branchAccess := actapp.NewBranchAccess(actDB, actapp.NewGetSessions(actStore.SessionEntries)).WithExisting(actStore.ExistingBranches)

		reg := wire.NewRegistry()
		convStore := conversationdata.New(convDB, reg)
		svc := app.NewService(convStore.Bind, convStore)
		deps := app.Deps{
			Tx:    convDB,
			Clock: clk,
			Bind:  func(tx store.Tx, _ app.FactSink) app.Repos { return svc.Bind(tx, noopFacts{}) },
		}

		mux := http.NewServeMux()
		httpapi.Register(mux, svc, deps, httpapi.Config{
			Space:    space,
			Registry: reg,
			Branches: branchAccess,
			Clock:    clk,
			Log:      slog.New(slog.DiscardHandler),
		})
		f := &convFixture{t: t, h: mux}

		// Create one cloud space file entry.
		p, err := filesdomain.ParsePath("Docs/shared.txt")
		if err != nil {
			t.Fatal(err)
		}
		ev, err := filesapp.NewWriteEntry(db, fbind, lfs, clk, fcfg).Do(ctx, filesapp.WriteRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Path: p, Data: []byte("shared spec"), MediaType: "text/plain",
		})
		if err != nil {
			t.Fatal(err)
		}

		const visibleCount = 12
		var refs []filesdomain.FileReference
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			cr := convStore.Bind(tx, noopFacts{})
			ar := actStore.Bind(tx)
			for i := range visibleCount {
				treeID := kernel.TreeID(fmt.Sprintf("t-%02d", i))
				branchID := kernel.BranchID(fmt.Sprintf("b-%02d", i))
				title := fmt.Sprintf("Branch Title %02d", i)
				if err := app.NewOpenRoot().Do(ctx, cr, "o1", treeID, branchID, clk.Now()); err != nil {
					return err
				}
				if _, err := cr.Metas().AutoTitle(ctx, branchID, domain.Title{Text: title, Source: wire.TitleUser}); err != nil {
					return err
				}
				if err := ar.Entries.Put(ctx, actdomain.Entry{
					Owner: "o1", Tree: treeID, Branch: branchID, Title: title, Listed: true,
					LastActivityAt: clk.Now().Add(time.Duration(i) * time.Second),
				}); err != nil {
					return err
				}
				refs = append(refs, filesdomain.FileReference{
					Owner: "o1", ObjectID: ev.ObjectID, FileID: ev.FileID,
					RefKind: filesdomain.RefKindConvNode, RefScope: string(treeID),
					BranchID: branchID, NodeID: kernel.NodeID(fmt.Sprintf("n-%02d", i)),
					RefID: fmt.Sprintf("conv:%s:n-%02d:0", branchID, i), CreatedAt: clk.Now(),
				})
			}
			// Two invisible branches: one absent from activity_entries, one owned by another user.
			for _, hidden := range []struct {
				id    kernel.BranchID
				owner kernel.OwnerID
			}{
				{id: "b-hidden", owner: ""},
				{id: "b-foreign", owner: "o2"},
			} {
				if hidden.owner != "" {
					if err := ar.Entries.Put(ctx, actdomain.Entry{
						Owner: hidden.owner, Tree: "t-other", Branch: hidden.id, Title: "Secret", Listed: true,
						LastActivityAt: clk.Now(),
					}); err != nil {
						return err
					}
				}
				refs = append(refs, filesdomain.FileReference{
					Owner: "o1", ObjectID: ev.ObjectID, FileID: ev.FileID,
					RefKind: filesdomain.RefKindConvNode, RefScope: "t-hidden",
					BranchID: hidden.id, NodeID: "n-hide",
					RefID: fmt.Sprintf("conv:%s:n-hide:0", hidden.id), CreatedAt: clk.Now(),
				})
			}
			return fbind.Rows(tx).InsertReferences(refs)
		}); err != nil {
			t.Fatal(err)
		}

		// Create a 1-branch baseline file entry to compare exact SQL statement count.
		pSingle, err := filesdomain.ParsePath("Docs/single.txt")
		if err != nil {
			t.Fatal(err)
		}
		evSingle, err := filesapp.NewWriteEntry(db, fbind, lfs, clk, fcfg).Do(ctx, filesapp.WriteRequest{
			Actor: filesdomain.Actor{Owner: "o1"}, Path: pSingle, Data: []byte("one"), MediaType: "text/plain",
		})
		if err != nil {
			t.Fatal(err)
		}
		if err := db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
			return fbind.Rows(tx).InsertReferences([]filesdomain.FileReference{{
				Owner: "o1", ObjectID: evSingle.ObjectID, FileID: evSingle.FileID,
				RefKind: filesdomain.RefKindConvNode, RefScope: "t-00",
				BranchID: "b-00", NodeID: "n-00",
				RefID: "conv:b-00:n-00:0:single", CreatedAt: clk.Now(),
			}})
		}); err != nil {
			t.Fatal(err)
		}

		doRefReq := func(fileID filesdomain.FileID) (*httptest.ResponseRecorder, storetest.MeterCounts) {
			before := meter.Counts()
			req := httptest.NewRequest(http.MethodGet, "/cloud-space/entries/"+string(fileID)+"/references", nil)
			req = req.WithContext(meter.Watch(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: "o1"})))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			return rec, meter.Counts().Sub(before)
		}

		rec1, cost1 := doRefReq(evSingle.FileID)
		if rec1.Code != http.StatusOK {
			t.Fatalf("GET 1-branch references = %d %s", rec1.Code, rec1.Body.String())
		}

		// Reset DB read counters before issuing GET /cloud-space/entries/{id}/references for 12+2 branches.
		actDB.reads.Store(0)
		convDB.reads.Store(0)

		rec, cost12 := doRefReq(ev.FileID)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET references = %d %s", rec.Code, rec.Body.String())
		}
		if got := actDB.reads.Load(); got != 1 {
			t.Fatalf("activity DB reads = %d, want 1", got)
		}
		if got := convDB.reads.Load(); got != 1 {
			t.Fatalf("conversation DB reads = %d, want 1", got)
		}
		if cost12.Statements != cost1.Statements {
			t.Fatalf("entryReferences SQL statements grew with branch count: 12 branches=%d vs 1 branch=%d", cost12.Statements, cost1.Statements)
		}
		_ = f

		var body struct {
			References []struct {
				BranchID string `json:"branch_id"`
				Title    string `json:"title"`
			} `json:"references"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.References) != visibleCount {
			t.Fatalf("references len = %d, want %d: %s", len(body.References), visibleCount, rec.Body.String())
		}
		gotTitles := make(map[string]string, len(body.References))
		for _, r := range body.References {
			gotTitles[r.BranchID] = r.Title
		}
		for i := range visibleCount {
			bid := fmt.Sprintf("b-%02d", i)
			want := fmt.Sprintf("Branch Title %02d", i)
			if gotTitles[bid] != want {
				t.Fatalf("branch %s title = %q, want %q", bid, gotTitles[bid], want)
			}
		}
		if _, leaked := gotTitles["b-hidden"]; leaked {
			t.Fatal("hidden branch leaked into references")
		}
		if _, leaked := gotTitles["b-foreign"]; leaked {
			t.Fatal("foreign branch leaked into references")
		}
	}, matrix.Wrap(meter.Wrap))
}
