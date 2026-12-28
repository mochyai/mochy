package app_test

import (
	"bytes"
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

type countingReadDB struct {
	store.DB
	inTx  atomic.Int64
	reads atomic.Int64
}

func (c *countingReadDB) InTx(ctx context.Context, fn func(ctx context.Context, tx store.Tx) error, opts ...store.TxOption) error {
	c.inTx.Add(1)
	return c.DB.InTx(ctx, fn, opts...)
}

func (c *countingReadDB) Read(ctx context.Context, fn func(ctx context.Context, s store.Snapshot) error) error {
	c.reads.Add(1)
	return c.DB.Read(ctx, fn)
}

func TestFilesPureReadsUseSnapshotReadNotWriteTx(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		// Seed one attachment and one space entry via normal writes.
		kSeed := f.keys(false)
		draft, err := kSeed.UploadDraft(f.ctx, app.UploadRequest{
			Actor: user, Kind: app.UploadFile, Filename: "doc.txt", MediaType: "text/plain", Data: []byte("hello"),
		}, "read-outside-tx")
		if err != nil {
			t.Fatal(err)
		}
		ev := f.mustWrite(user, "docs/doc.txt", "hello", "")

		cdb := &countingReadDB{DB: f.db}
		ka := app.NewKeyAccess(cdb, f.bind)
		sp := app.NewSpace(cdb, f.bind, f.blobs, f.clock, f.cfg, []byte("secret-key-32-bytes-0123456789ab"), 10*time.Minute)
		refs := app.NewRefService(cdb, f.bind, f.clock, f.cfg)

		if _, err := ka.Do(f.ctx, user.Owner, draft.Key); err != nil {
			t.Fatalf("KeyAccess: %v", err)
		}
		if _, err := sp.Stat(f.ctx, user.Owner, ev.Path); err != nil {
			t.Fatalf("Stat: %v", err)
		}
		if _, err := sp.StatByFileID(f.ctx, user.Owner, ev.FileID); err != nil {
			t.Fatalf("StatByFileID: %v", err)
		}
		if _, err := sp.Browse(f.ctx, user.Owner, domain.Path{}, ""); err != nil {
			t.Fatalf("Browse: %v", err)
		}
		if err := refs.CheckRefLive(f.ctx, user.Owner, "", ev.FileID, draft.Key); err != nil {
			t.Fatalf("CheckRefLive: %v", err)
		}
		if _, err := refs.ResolveBranchAttachments(f.ctx, user.Owner, []app.BranchAttachmentQuery{
			{RefID: "b1:n1:0", FileID: ev.FileID, Key: draft.Key},
		}, true); err != nil {
			t.Fatalf("ResolveBranchAttachments: %v", err)
		}

		if got := cdb.inTx.Load(); got != 0 {
			t.Fatalf("pure reads opened %d write InTx transactions, want 0", got)
		}
		if got := cdb.reads.Load(); got < 6 {
			t.Fatalf("pure reads opened %d Read snapshots, want at least 6", got)
		}
	})
}

func TestStreamingUploadSpillsAndEnforcesBound(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		lim, err := domain.NewLimits(map[domain.Use]int64{
			domain.UseAttachment: 6 << 20,
			domain.UseEntry:      6 << 20,
		}, 15*time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		grants, err := domain.NewGrantTable()
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := app.NewConfig(lim, grants, testPolicy)
		if err != nil {
			t.Fatal(err)
		}
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, cfg, []byte("secret-key-32-bytes-0123456789ab"), 10*time.Minute)
		pg := app.NewPutGrants([]byte("secret-key-32-bytes-0123456789ab"), 10*time.Minute, f.db, f.bind, f.blobs, f.clock, cfg)

		// 5 MiB payload exceeds spoolMemCap (4 MiB) and exercises temp-file spilling.
		payload := bytes.Repeat([]byte("A"), 5<<20)
		target := path(t, "big/file.bin")
		tok, err := pg.Mint(user.Owner, target, "application/octet-stream")
		if err != nil {
			t.Fatal(err)
		}
		ev, err := pg.Put(f.ctx, tok, "application/octet-stream", bytes.NewReader(payload))
		if err != nil {
			t.Fatalf("PutGrants streaming 5 MiB: %v", err)
		}
		if ev.Size != int64(len(payload)) || ev.Hash != domain.HashOf(payload) {
			t.Fatalf("entry = %+v, want size %d", ev, len(payload))
		}

		// Oversized stream (> 6 MiB) is rejected with ErrTooLarge.
		oversized := bytes.Repeat([]byte("B"), (6<<20)+1)
		if _, err := sp.PutStream(f.ctx, user.Owner, path(t, "big/too-big.bin"), bytes.NewReader(oversized), "application/octet-stream", nil); !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("oversized PutStream = %v, want ErrTooLarge", err)
		}
	})
}
