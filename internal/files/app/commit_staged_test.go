package app_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// overwritingBlobs wraps a blob store so Put overwrites an existing key,
// matching S3-compatible stores that omit conditional create headers.
type overwritingBlobs struct {
	app.Blobs
	mu      sync.Mutex
	onGet   func(key string)
	failPut func(key string) error
}

func (b *overwritingBlobs) Put(ctx context.Context, key string, r io.Reader, o blob.PutOpts) (blob.Info, error) {
	b.mu.Lock()
	fail := b.failPut
	b.mu.Unlock()
	if fail != nil {
		if err := fail(key); err != nil {
			return blob.Info{}, err
		}
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return blob.Info{}, err
	}
	if err := b.Blobs.Delete(ctx, key); err != nil {
		return blob.Info{}, err
	}
	return b.Blobs.Put(ctx, key, bytes.NewReader(data), o)
}

func (b *overwritingBlobs) Get(ctx context.Context, key string, o blob.GetOpts) (io.ReadCloser, blob.Info, error) {
	rc, info, err := b.Blobs.Get(ctx, key, o)
	if err != nil {
		return nil, blob.Info{}, err
	}
	b.mu.Lock()
	hook := b.onGet
	b.mu.Unlock()
	if hook != nil {
		hook(key)
	}
	return rc, info, nil
}

// TestStagedCommitPinsDigestBeforeFinalPut verifies that concurrent commits of
// a staged upload cannot race distinct bytes onto the final key even on a blob
// store that permits overwrites.
func TestStagedCommitPinsDigestBeforeFinalPut(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		blobs := &overwritingBlobs{Blobs: f.blobs}
		sp := app.NewSpace(f.db, f.bind, blobs, f.clock, f.cfg, []byte("k"), 10*time.Minute)
		keys := app.NewKeys(f.db, f.bind, blobs, false, f.clock, f.cfg)
		commit := app.NewCommitUpload(f.db, f.bind, blobs, f.clock, f.cfg)

		pre, err := keys.PresignNamed(f.ctx, user.Owner, "images/uploaded", "race.png", "image/png")
		must(t, err)
		staging := blob.StagingKey(pre.Key)

		first := []byte("image-A-bytes")
		second := []byte("image-B-bytes")
		putStage := func(data []byte) {
			t.Helper()
			_, err := blobs.Put(f.ctx, staging, bytes.NewReader(data), blob.PutOpts{
				ContentType: "image/png", Size: int64(len(data)), SHA256: summaryHashes(data),
			})
			must(t, err)
		}
		putStage(first)

		var id domain.ObjectID
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			o, _, err := f.bind.Bind(ctx, tx).ObjectByKey(user.Owner, pre.Key)
			id = o.ID()
			return err
		}))

		// Pause the first reader right after it reads first from staging,
		// overwrite staging with second, let the second reader read second,
		// then release both to race into Measure and Put.
		firstRead := make(chan struct{})
		releaseBoth := make(chan struct{})
		secondRead := make(chan struct{})
		var reads sync.Mutex
		nReads := 0
		blobs.onGet = func(key string) {
			if key != staging {
				return
			}
			reads.Lock()
			nReads++
			n := nReads
			reads.Unlock()
			switch n {
			case 1:
				close(firstRead)
				<-releaseBoth
			case 2:
				close(secondRead)
				<-releaseBoth
			}
		}

		type result struct {
			c   app.Committed
			err error
		}
		r1 := make(chan result, 1)
		r2 := make(chan result, 1)
		go func() {
			c, err := commit.Do(f.ctx, user, id, "")
			r1 <- result{c, err}
		}()
		<-firstRead
		putStage(second)
		go func() {
			c, err := commit.Do(f.ctx, user, id, "")
			r2 <- result{c, err}
		}()
		<-secondRead
		blobs.mu.Lock()
		blobs.onGet = nil
		blobs.mu.Unlock()
		close(releaseBoth)

		res1, res2 := <-r1, <-r2
		if res1.err != nil && res2.err != nil {
			t.Fatalf("both commits failed: %v / %v", res1.err, res2.err)
		}
		// If the loser errored, it may only be because staging no longer matched
		// the winner's pinned digest; otherwise both return the same digest.
		var winner app.ObjectMeta
		for _, res := range []result{res1, res2} {
			if res.err == nil {
				if winner.ID == "" {
					winner = res.c.Object
				} else if res.c.Object.Hash != winner.Hash {
					t.Fatalf("commits returned distinct hashes: %s vs %s", winner.Hash, res.c.Object.Hash)
				}
			} else if !errors.Is(res.err, domain.ErrContentMismatch) {
				t.Fatalf("unexpected loser error: %v", res.err)
			}
		}

		// The committed blob at pre.Key must match the digest stored in the DB.
		rc, info, err := blobs.Get(f.ctx, pre.Key, blob.Whole)
		must(t, err)
		got, err := io.ReadAll(rc)
		rc.Close()
		must(t, err)
		if domain.HashOf(got) != winner.Hash || info.SHA256 != blob.SHA256(winner.Hash) {
			t.Fatalf("final blob hash %s (meta %x) != committed DB hash %s", domain.HashOf(got), info.SHA256, winner.Hash)
		}
		ev, err := sp.Stat(f.ctx, user.Owner, path(t, "images/uploaded/race.png"))
		must(t, err)
		if ev.Hash != winner.Hash {
			t.Fatalf("space entry hash %s != committed DB hash %s", ev.Hash, winner.Hash)
		}
	})
}

// TestStagedCommitCrashRecovery checks resuming after Measure pinned the
// digest in the database before the final blob was written, and after the
// final blob was written before the final commit transaction ran.
func TestStagedCommitCrashRecovery(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		blobs := &overwritingBlobs{Blobs: f.blobs}
		keys := app.NewKeys(f.db, f.bind, blobs, false, f.clock, f.cfg)
		commit := app.NewCommitUpload(f.db, f.bind, blobs, f.clock, f.cfg)

		pre, err := keys.PresignNamed(f.ctx, user.Owner, "images/uploaded", "recover.png", "image/png")
		must(t, err)
		staging := blob.StagingKey(pre.Key)
		original := []byte("original-png")
		tampered := []byte("tampered-png")
		putStage := func(data []byte) {
			t.Helper()
			_, err := blobs.Put(f.ctx, staging, bytes.NewReader(data), blob.PutOpts{
				ContentType: "image/png", Size: int64(len(data)), SHA256: summaryHashes(data),
			})
			must(t, err)
		}
		putStage(original)

		var id domain.ObjectID
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			o, _, err := f.bind.Bind(ctx, tx).ObjectByKey(user.Owner, pre.Key)
			id = o.ID()
			return err
		}))

		// Fail the Put to pre.Key so Measure lands in DB while pre.Key stays absent.
		errTransient := errors.New("injected blob put failure")
		blobs.failPut = func(key string) error {
			if key == pre.Key {
				return errTransient
			}
			return nil
		}
		if _, err := commit.Do(f.ctx, user, id, ""); !errors.Is(err, errTransient) {
			t.Fatalf("first CommitUpload = %v, want injected error", err)
		}
		blobs.failPut = nil

		// Overwriting staging with other bytes must be rejected and never written to pre.Key.
		putStage(tampered)
		if _, err := commit.Do(f.ctx, user, id, ""); !errors.Is(err, domain.ErrContentMismatch) {
			t.Fatalf("CommitUpload with tampered staging = %v, want ErrContentMismatch", err)
		}
		if _, err := blobs.Stat(f.ctx, pre.Key); !errors.Is(err, blob.ErrNotFound) {
			t.Fatalf("final key after mismatch = %v, want ErrNotFound", err)
		}

		// Restoring the pinned bytes lets recovery finish cleanly.
		putStage(original)
		got, err := commit.Do(f.ctx, user, id, "")
		must(t, err)
		if got.Object.Hash != domain.HashOf(original) {
			t.Fatalf("recovered hash = %s, want %s", got.Object.Hash, domain.HashOf(original))
		}
		if !f.has(pre.Key) {
			t.Fatal("final key missing after recovery")
		}

		// Crash after final key was written but before final commit: tampering
		// staging afterward must not affect recovery because the final key is read first.
		pre2, err := keys.PresignNamed(f.ctx, user.Owner, "images/uploaded", "frozen.png", "image/png")
		must(t, err)
		staging2 := blob.StagingKey(pre2.Key)
		_, err = blobs.Put(f.ctx, staging2, bytes.NewReader(original), blob.PutOpts{
			ContentType: "image/png", Size: int64(len(original)), SHA256: summaryHashes(original),
		})
		must(t, err)
		var id2 domain.ObjectID
		must(t, f.db.InTx(f.ctx, func(ctx context.Context, tx store.Tx) error {
			o, _, err := f.bind.Bind(ctx, tx).ObjectByKey(user.Owner, pre2.Key)
			id2 = o.ID()
			return err
		}))
		// Fail the space entry Put (not pre2.Key) so Measure and pre2.Key Put both succeed.
		blobs.failPut = func(key string) error {
			if key != pre2.Key && key != staging2 {
				return errTransient
			}
			return nil
		}
		if _, err := commit.Do(f.ctx, user, id2, ""); !errors.Is(err, errTransient) {
			t.Fatalf("CommitUpload failing on space entry = %v, want injected error", err)
		}
		blobs.failPut = nil
		_, err = blobs.Put(f.ctx, staging2, bytes.NewReader(tampered), blob.PutOpts{
			ContentType: "image/png", Size: int64(len(tampered)), SHA256: summaryHashes(tampered),
		})
		must(t, err)
		got2, err := commit.Do(f.ctx, user, id2, "")
		must(t, err)
		if got2.Object.Hash != domain.HashOf(original) {
			t.Fatalf("frozen recovery hash = %s, want %s", got2.Object.Hash, domain.HashOf(original))
		}
	})
}
