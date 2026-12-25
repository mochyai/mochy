package app_test

import (
	"bytes"
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/blobtest"
	"github.com/mochyai/mochy/internal/files/app"
	filesdata "github.com/mochyai/mochy/internal/files/data"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func TestMain(m *testing.M) { os.Exit(matrix.Main(m)) }

var t0 = time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)

var testPolicy = app.ReclaimPolicy{
	SignTTL: 10 * time.Minute, SignGetTTL: time.Hour, ReadDeadline: 5 * time.Minute,
	UploadGrace: 2 * time.Minute, ReadGrace: time.Hour,
}

const (
	pendingTTL = 30 * time.Minute
	time10s    = 10 * time.Second
)

var (
	user  = domain.Actor{Owner: "u1"}
	other = domain.Actor{Owner: "u2"}
	mem   = domain.Actor{Owner: "u1", Consumer: domain.ConsumerMemory}
)

// The jobs table stands in for work's queue: the test Work writes it in the
// caller's tx, so a reclaim commits and rolls back with the rows.
const jobsTable = `CREATE TABLE app_test_jobs (kind TEXT NOT NULL, k TEXT NOT NULL, payload TEXT NOT NULL,
	due TEXT NOT NULL, PRIMARY KEY (kind, k));`

var testMigrations = store.Migrations{Component: "files_app_test",
	PG:     fstest.MapFS{"0001_jobs.sql": {Data: []byte(jobsTable)}},
	SQLite: fstest.MapFS{"0001_jobs.sql": {Data: []byte(jobsTable)}},
}

// testWork records every reclaim item in the tx and keeps the ctx it was
// queued with.
type testWork struct {
	mu  sync.Mutex
	got []context.Context
}

func (w *testWork) EnqueueTx(ctx context.Context, tx store.Tx, req workapp.EnqueueReq) (workdomain.ItemID, bool, error) {
	w.mu.Lock()
	w.got = append(w.got, ctx)
	w.mu.Unlock()
	_, err := query.Of(tx).Exec(`INSERT INTO app_test_jobs (kind, k, payload, due) VALUES (?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		string(req.Kind), string(req.Key), string(req.Payload), req.Due.Format(time.RFC3339Nano))
	return "", false, err
}

type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *clock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
}

// countedStore counts Apply calls, so a test can say a use case wrote
// nothing without reading rows.
type countedStore struct {
	app.Store
	f *fx
}

func (s countedStore) Apply(ch app.Changes) error {
	s.f.mu.Lock()
	s.f.applies++
	s.f.mu.Unlock()
	return s.Store.Apply(ch)
}

// testBlobs is blobtest.Mem that records the sign options it was asked
// for. It passes the same contract; a test reads the recorded options.
type testBlobs struct {
	*blobtest.Mem
	mu   sync.Mutex
	opts []blob.SignOpts
}

func (b *testBlobs) SignedURL(ctx context.Context, key string, o blob.SignOpts) (blob.Signed, error) {
	sg, err := b.Mem.SignedURL(ctx, key, o)
	if err != nil {
		return blob.Signed{}, err
	}
	b.mu.Lock()
	b.opts = append(b.opts, o)
	b.mu.Unlock()
	return sg, nil
}

func (b *testBlobs) signs() []blob.SignOpts {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.opts)
}

func (b *testBlobs) signCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return len(b.opts)
}

// fx is files/app over the real store and the shared in-memory blob store.
type fx struct {
	t       *testing.T
	ctx     context.Context
	db      store.DB
	bind    app.Binder
	blobs   *testBlobs
	clock   *clock
	cfg     app.Config
	lim     domain.Limits
	work    *testWork
	fault   *storetest.CommitFault
	mu      sync.Mutex
	applies int
}

// runStore runs fn on a migrated instance of each engine; PG needs
// TEST_DATABASE_DSN and is skipped without it.
func runStore(t *testing.T, fn func(t *testing.T, f *fx)) {
	t.Helper()
	fault := &storetest.CommitFault{}
	matrix.Run(t, []store.Migrations{filesdata.Migrations(), testMigrations},
		func(t *testing.T, db store.DB) { fn(t, newFx(t, db, fault)) }, matrix.Fault(fault))
}

func newFx(t *testing.T, db store.DB, fault *storetest.CommitFault) *fx {
	t.Helper()
	lim, err := domain.NewLimits(map[domain.Use]int64{domain.UseAttachment: 64, domain.UseEntry: 32}, pendingTTL)
	if err != nil {
		t.Fatal(err)
	}
	g, err := domain.NewGrantTable(
		domain.Grant{Prefix: ".memory/", Consumer: domain.ConsumerMemory, UserAccess: domain.ReadOnly},
		domain.Grant{Prefix: "skills/", Consumer: domain.ConsumerAgent, UserAccess: domain.ReadWrite},
	)
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := app.NewConfig(lim, g, testPolicy)
	if err != nil {
		t.Fatal(err)
	}
	c := &clock{now: t0}
	blobs := &testBlobs{Mem: blobtest.NewMem(t)}
	blobs.Now = c.Now // signed URLs expire by the test's clock
	f := &fx{t: t, ctx: t.Context(), db: db, blobs: blobs, clock: c, cfg: cfg, lim: lim, work: &testWork{}, fault: fault}
	f.bind = app.Binder{
		Rows: func(s store.Snapshot) app.Store { return countedStore{Store: filesdata.Bind(s), f: f} },
		Work: f.work,
	}
	return f
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func path(t *testing.T, s string) domain.Path {
	t.Helper()
	p, err := domain.ParsePath(s)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func declOf(s string) domain.Declared {
	return domain.Declared{Size: int64(len(s)), Hash: domain.HashOf([]byte(s)), MediaType: "text/plain"}
}

func putOpts(d domain.Declared) blob.PutOpts {
	return blob.PutOpts{ContentType: d.MediaType, Size: d.Size, SHA256: blob.SHA256(d.Hash)}
}

func (f *fx) put(key string, data []byte, o blob.PutOpts) error {
	_, err := f.blobs.Put(f.ctx, key, bytes.NewReader(data), o)
	return err
}

func (f *fx) has(key string) bool {
	_, err := f.blobs.Stat(f.ctx, key)
	return err == nil
}

func (f *fx) blobCount() int {
	n := 0
	for range f.blobs.List(f.ctx, "") {
		n++
	}
	return n
}

// object reads an object row; the owner is part of the key.
func (f *fx) object(owner kernel.OwnerID, id domain.ObjectID) (domain.Object, app.Version, bool) {
	f.t.Helper()
	var o domain.Object
	var v app.Version
	err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) (err error) {
		o, v, err = filesdata.Bind(tx).Object(owner, id)
		return err
	})
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Object{}, 0, false
	}
	if err != nil {
		f.t.Fatalf("read object %s: %v", id, err)
	}
	return o, v, true
}

func (f *fx) objectByIdem(owner kernel.OwnerID, idem string) (domain.Object, app.Version, bool) {
	f.t.Helper()
	var o domain.Object
	var v app.Version
	err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) (err error) {
		o, v, err = filesdata.Bind(tx).ObjectByIdem(owner, idem)
		return err
	})
	if errors.Is(err, domain.ErrNotFound) {
		return domain.Object{}, 0, false
	}
	if err != nil {
		f.t.Fatalf("read object by idem %q: %v", idem, err)
	}
	return o, v, true
}

// entry reads an entry's row.
func (f *fx) entry(owner kernel.OwnerID, p domain.Path) (domain.SpaceEntry, bool) {
	f.t.Helper()
	var e domain.SpaceEntry
	err := f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) (err error) {
		e, err = filesdata.Bind(tx).Entry(owner, p)
		return err
	})
	if errors.Is(err, domain.ErrNotFound) {
		return domain.SpaceEntry{}, false
	}
	if err != nil {
		f.t.Fatalf("read entry %s: %v", p, err)
	}
	return e, true
}

// key is the blob key of the stored object id.
func (f *fx) key(owner kernel.OwnerID, id domain.ObjectID) string {
	f.t.Helper()
	o, _, ok := f.object(owner, id)
	if !ok {
		f.t.Fatalf("object %s not stored", id)
	}
	return o.Key()
}

// reclaim reports the queued reclaim item of (id, stage) and when it is due.
func (f *fx) reclaim(id domain.ObjectID, s app.Stage) (time.Time, bool) {
	f.t.Helper()
	var due string
	err := f.db.Read(f.ctx, func(_ context.Context, snap store.Snapshot) error {
		return query.Of(snap).QueryRow(`SELECT due FROM app_test_jobs WHERE kind = ? AND k = ?`,
			app.KindReclaim, string(id)+"@"+string(s)).Scan(&due)
	})
	if errors.Is(err, store.ErrNotFound) {
		return time.Time{}, false
	}
	if err != nil {
		f.t.Fatalf("read reclaim %s@%s: %v", id, s, err)
	}
	at, err := time.Parse(time.RFC3339Nano, due)
	if err != nil {
		f.t.Fatalf("parse reclaim due %q: %v", due, err)
	}
	return at, true
}

// pendingReclaimIDs is the object ids with a queued pending reclaim.
func (f *fx) pendingReclaimIDs() map[domain.ObjectID]bool {
	f.t.Helper()
	out := map[domain.ObjectID]bool{}
	err := f.db.Read(f.ctx, func(_ context.Context, snap store.Snapshot) error {
		rows, err := query.Of(snap).Query(`SELECT k FROM app_test_jobs WHERE kind = ?`, app.KindReclaim)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var k string
			if err := rows.Scan(&k); err != nil {
				return err
			}
			id, stage, ok := strings.Cut(k, "@")
			if ok && stage == string(app.StagePending) {
				out[domain.ObjectID(id)] = true
			}
		}
		return rows.Err()
	})
	if err != nil {
		f.t.Fatalf("read pending reclaims: %v", err)
	}
	return out
}

func (f *fx) begin(a domain.Actor, use domain.Use, d domain.Declared, target string) (app.Upload, error) {
	var p domain.Path
	if target != "" {
		p = path(f.t, target)
	}
	return app.NewBeginUpload(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx,
		app.BeginRequest{Actor: a, Use: use, Declared: d, Target: p})
}

func (f *fx) commit(a domain.Actor, id domain.ObjectID, expected domain.EntryToken) (app.Committed, error) {
	return app.NewCommitUpload(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, a, id, expected)
}

// write stores content at p through WriteEntry and returns the new view.
func (f *fx) write(a domain.Actor, p, content string, expected domain.EntryToken) (domain.EntryView, error) {
	return app.NewWriteEntry(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, app.WriteRequest{
		Actor: a, Path: path(f.t, p), Data: []byte(content), MediaType: "text/plain", Expected: expected})
}

func (f *fx) mustWrite(a domain.Actor, p, content string, expected domain.EntryToken) domain.EntryView {
	f.t.Helper()
	v, err := f.write(a, p, content, expected)
	if err != nil {
		f.t.Fatalf("write %s: %v", p, err)
	}
	return v
}

func (f *fx) attach(a domain.Actor, key, content string) (domain.ObjectID, error) {
	return app.NewCreateAttachment(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, a, key, []byte(content), "image/png")
}

func (f *fx) upload(a domain.Actor, kind app.UploadKind, name, mediaType string, data []byte) (app.ObjectMeta, error) {
	return app.NewUploadAttachment(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, app.UploadRequest{
		Actor: a, Kind: kind, Filename: name, MediaType: mediaType, Data: data})
}

func (f *fx) uploadIn(a domain.Actor, dir, name string, data []byte) (app.ObjectMeta, error) {
	return app.NewUploadAttachment(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, app.UploadRequest{
		Actor: a, Kind: app.UploadFile, Dir: dir, Filename: name, MediaType: "text/plain", Data: data})
}

// uploadEntry begins and uploads content at p, ready to commit.
func (f *fx) uploadEntry(p, content string) domain.ObjectID {
	f.t.Helper()
	d := declOf(content)
	up, err := f.begin(user, domain.UseEntry, d, p)
	if err != nil {
		f.t.Fatal(err)
	}
	if err := f.put(domain.ObjectKey(user.Owner, up.ID), []byte(content), putOpts(d)); err != nil {
		f.t.Fatal(err)
	}
	return up.ID
}

func (f *fx) keys(public bool) *app.Keys {
	return app.NewKeys(f.db, f.bind, f.blobs, public, f.clock, f.cfg)
}

func (f *fx) grants() *app.PutGrants {
	return app.NewPutGrants([]byte("k"), 10*time.Minute, f.db, f.bind, f.blobs, f.clock, f.cfg)
}

func (f *fx) reclaimRun(owner string, id domain.ObjectID, s app.Stage) (time.Time, error) {
	return app.NewReclaimObject(f.db, f.bind, f.blobs, f.clock, f.cfg).Do(f.ctx, kernel.OwnerID(owner), id, s)
}

func (f *fx) browse(dir, q string) domain.Browsed {
	f.t.Helper()
	d, err := domain.ParseDir(dir)
	if err != nil {
		f.t.Fatal(err)
	}
	b, err := app.NewBrowseSpace(f.db, f.bind, f.cfg).Do(f.ctx, user, d, q)
	if err != nil {
		f.t.Fatalf("browse %q %q: %v", dir, q, err)
	}
	return b
}

func names(b domain.Browsed) []string {
	var out []string
	for _, d := range b.Dirs {
		out = append(out, d.String()+"/")
	}
	for _, e := range b.Entries {
		out = append(out, e.Path.String())
	}
	return out
}

func summaryHashes(b []byte) blob.SHA256 { return blob.SHA256(domain.HashOf(b)) }
