package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/files/app"
	"github.com/mochyai/mochy/internal/files/domain"
	"github.com/mochyai/mochy/internal/store"
)

// directTestBlobs wraps testBlobs to advertise PublicURLReachable == true and
// record SignOpts passed to SignedURL.
type directTestBlobs struct {
	*testBlobs
	lastOpts []blob.SignOpts
}

func (d *directTestBlobs) Capabilities() blob.Caps {
	return blob.Caps{PublicURLReachable: true}
}

func (d *directTestBlobs) SignedURL(ctx context.Context, key string, o blob.SignOpts) (blob.Signed, error) {
	d.lastOpts = append(d.lastOpts, o)
	sg, err := d.testBlobs.SignedURL(ctx, key, o)
	if err != nil {
		return blob.Signed{}, err
	}
	sg.URL = "https://storage.example.test/" + key
	return sg, nil
}

func TestDirectPlanAndCommitEntryUploads(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		dbBlobs := &directTestBlobs{testBlobs: f.blobs}
		sp := app.NewSpace(f.db, f.bind, dbBlobs, f.clock, f.cfg, []byte("k"), time.Minute)
		if !sp.PublicURLReachable() {
			t.Fatal("PublicURLReachable = false, want true")
		}

		// Local non-reachable blob store reports PublicURLReachable == false.
		localSp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
		if localSp.PublicURLReachable() {
			t.Fatal("local PublicURLReachable = true, want false")
		}

		// Initial upload via direct PlanServerUpload with SHA-256.
		body1 := []byte("v1 content")
		body2 := []byte("v2 content")
		items := []domain.ManifestItem{
			{Path: "docs/a.txt", Size: int64(len(body1)), Hash: domain.HashOf(body1), MediaType: "text/plain"},
			{Path: "docs/b.txt", Size: int64(len(body2)), Hash: domain.HashOf(body2), MediaType: "text/plain"},
			{Path: "docs/md5only.txt", Size: 3, MD5: domain.MD5Of([]byte("abc")), MediaType: "text/plain"},
			{Path: ".memory/a.md", Size: 3, Hash: domain.HashOf([]byte("abc")), MediaType: "text/markdown"},
		}
		plans, err := sp.PlanServerUpload(f.ctx, user.Owner, items)
		must(t, err)
		if plans[0].Upload == nil || plans[0].Grant != "" || !strings.HasPrefix(plans[0].Upload.Signed.URL, "https://") {
			t.Fatalf("plan[0] = %+v, want direct upload", plans[0])
		}
		if plans[1].Upload == nil || plans[1].Grant != "" {
			t.Fatalf("plan[1] = %+v, want direct upload", plans[1])
		}
		if plans[2].Upload != nil || plans[2].Grant == "" {
			t.Fatalf("plan[2] (md5 only) = %+v, want legacy grant", plans[2])
		}
		if plans[3].Item.Verdict != domain.Rejected {
			t.Fatalf("plan[3] (protected prefix) = %+v, want Rejected", plans[3])
		}

		// Simulate client direct PUTs into blob store at each pending object key.
		k1 := strings.TrimPrefix(plans[0].Upload.Signed.URL, "https://storage.example.test/")
		k2 := strings.TrimPrefix(plans[1].Upload.Signed.URL, "https://storage.example.test/")
		if _, err := f.blobs.Put(f.ctx, k1, bytes.NewReader(body1), blob.PutOpts{Size: int64(len(body1)), SHA256: sha256.Sum256(body1), ContentType: "text/plain"}); err != nil {
			t.Fatal(err)
		}
		if _, err := f.blobs.Put(f.ctx, k2, bytes.NewReader(body2), blob.PutOpts{Size: int64(len(body2)), SHA256: sha256.Sum256(body2), ContentType: "text/plain"}); err != nil {
			t.Fatal(err)
		}

		views, err := sp.CommitEntryUploads(f.ctx, user.Owner, []domain.ObjectID{plans[0].Upload.ID, plans[1].Upload.ID})
		must(t, err)
		if len(views) != 2 || views[0].Path.String() != "docs/a.txt" || views[1].Path.String() != "docs/b.txt" {
			t.Fatalf("committed views = %+v", views)
		}
		origFileID := views[0].FileID

		// Overwrite docs/a.txt via PlanServerUpload + CommitEntryUploads preserves FileID and bumps Version.
		body1v2 := []byte("v1 updated content")
		plans2, err := sp.PlanServerUpload(f.ctx, user.Owner, []domain.ManifestItem{
			{Path: "docs/a.txt", Size: int64(len(body1v2)), Hash: domain.HashOf(body1v2), MediaType: "text/plain"},
		})
		must(t, err)
		if plans2[0].Upload == nil {
			t.Fatalf("overwrite plan = %+v, want direct upload", plans2[0])
		}
		k3 := strings.TrimPrefix(plans2[0].Upload.Signed.URL, "https://storage.example.test/")
		if _, err := f.blobs.Put(f.ctx, k3, bytes.NewReader(body1v2), blob.PutOpts{Size: int64(len(body1v2)), SHA256: sha256.Sum256(body1v2), ContentType: "text/plain"}); err != nil {
			t.Fatal(err)
		}

		committed2, err := sp.CommitEntryUploads(f.ctx, user.Owner, []domain.ObjectID{plans2[0].Upload.ID})
		must(t, err)
		if len(committed2) != 1 || committed2[0].FileID != origFileID || committed2[0].Version != views[0].Version+1 {
			t.Fatalf("overwrite view = %+v, want fileID=%s version=%d", committed2[0], origFileID, views[0].Version+1)
		}

		// Re-planning with same SHA-256 reports Unchanged.
		replan, err := sp.PlanServerUpload(f.ctx, user.Owner, []domain.ManifestItem{
			{Path: "docs/a.txt", Size: int64(len(body1v2)), Hash: domain.HashOf(body1v2), MediaType: "text/plain"},
		})
		must(t, err)
		if replan[0].Item.Verdict != domain.Unchanged {
			t.Fatalf("replan verdict = %v, want Unchanged", replan[0].Item.Verdict)
		}

		// URL forces Attachment: true with Filename and authoritative ContentType set.
		dbBlobs.lastOpts = nil
		if _, _, err := sp.URL(f.ctx, user.Owner, path(t, "docs/a.txt")); err != nil {
			t.Fatal(err)
		}
		if len(dbBlobs.lastOpts) != 1 || !dbBlobs.lastOpts[0].Attachment || dbBlobs.lastOpts[0].Filename != "a.txt" || dbBlobs.lastOpts[0].ContentType != "text/plain" {
			t.Fatalf("URL sign opts = %+v, want Attachment=true Filename=a.txt ContentType=text/plain", dbBlobs.lastOpts)
		}
		if dbBlobs.lastOpts[0].Method != http.MethodGet {
			t.Fatalf("URL method = %q, want GET", dbBlobs.lastOpts[0].Method)
		}
		// URLWithAttachment / URLByFileIDWithAttachment forward Attachment: false and ContentType.
		dbBlobs.lastOpts = nil
		if _, _, err := sp.URLWithAttachment(f.ctx, user.Owner, path(t, "docs/a.txt"), false); err != nil {
			t.Fatal(err)
		}
		if _, _, err := sp.URLByFileIDWithAttachment(f.ctx, user.Owner, origFileID, false); err != nil {
			t.Fatal(err)
		}
		if len(dbBlobs.lastOpts) != 2 || dbBlobs.lastOpts[0].Attachment || dbBlobs.lastOpts[1].Attachment ||
			dbBlobs.lastOpts[0].ContentType != "text/plain" || dbBlobs.lastOpts[1].ContentType != "text/plain" {
			t.Fatalf("inline URL sign opts = %+v", dbBlobs.lastOpts)
		}
	})
}

func TestPutStreamUniqueRootSubdirAndCheck(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)

		// Root directory collision sequence: note.txt, note (1).txt, note (2).txt.
		for _, want := range []string{"note.txt", "note (1).txt", "note (2).txt"} {
			v, err := sp.PutStreamUnique(f.ctx, user.Owner, domain.Path{}, "note.txt", bytes.NewReader([]byte(want)), "text/plain", nil)
			must(t, err)
			if v.Path.String() != want {
				t.Fatalf("root PutStreamUnique path = %q, want %q", v.Path, want)
			}
		}

		// Subdirectory extensionless filename: docs/README, docs/README (1).
		dir := path(t, "docs")
		for _, want := range []string{"docs/README", "docs/README (1)"} {
			v, err := sp.PutStreamUnique(f.ctx, user.Owner, dir, "README", bytes.NewReader([]byte(want)), "text/plain", nil)
			must(t, err)
			if v.Path.String() != want {
				t.Fatalf("subdir PutStreamUnique path = %q, want %q", v.Path, want)
			}
		}

		// Check failure prevents publication and leaves next slot unoccupied.
		sentinel := errors.New("reject publish")
		_, err := sp.PutStreamUnique(f.ctx, user.Owner, dir, "README", bytes.NewReader([]byte("blocked")), "text/plain",
			func(context.Context, store.Tx) error { return sentinel })
		if !errors.Is(err, sentinel) {
			t.Fatalf("check error = %v, want %v", err, sentinel)
		}
		v, err := sp.PutStreamUnique(f.ctx, user.Owner, dir, "README", bytes.NewReader([]byte("ok")), "text/plain", nil)
		must(t, err)
		if v.Path.String() != "docs/README (2)" {
			t.Fatalf("post-reject path = %q, want %q", v.Path, "docs/README (2)")
		}
	})
}

type parallelStatBlobs struct {
	*directTestBlobs
	inFlight    atomic.Int32
	maxInFlight atomic.Int32
	statCalls   atomic.Int32
	entered     chan struct{}
	release     chan struct{}
	failKey     string
	failWait    chan struct{}
	canceled    atomic.Int32
}

func (b *parallelStatBlobs) Stat(ctx context.Context, key string) (blob.Info, error) {
	b.statCalls.Add(1)
	cur := b.inFlight.Add(1)
	for {
		prev := b.maxInFlight.Load()
		if cur <= prev || b.maxInFlight.CompareAndSwap(prev, cur) {
			break
		}
	}
	defer b.inFlight.Add(-1)

	if b.failKey != "" && key == b.failKey {
		if b.failWait != nil {
			select {
			case <-b.failWait:
			case <-ctx.Done():
				return blob.Info{}, ctx.Err()
			}
		}
		return blob.Info{}, errors.New("injected stat failure")
	}
	if b.entered != nil {
		select {
		case b.entered <- struct{}{}:
		default:
		}
	}
	if b.release != nil {
		select {
		case <-b.release:
		case <-ctx.Done():
			b.canceled.Add(1)
			return blob.Info{}, ctx.Err()
		}
	}
	return b.directTestBlobs.Stat(ctx, key)
}

func TestCommitEntryUploadsParallelDeduplicatedAndCancelOnError(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		const count = 12
		pb := &parallelStatBlobs{
			directTestBlobs: &directTestBlobs{testBlobs: f.blobs},
			entered:         make(chan struct{}, count),
			release:         make(chan struct{}),
		}
		sp := app.NewSpace(f.db, f.bind, pb, f.clock, f.cfg, []byte("k"), time.Minute)

		items := make([]domain.ManifestItem, count)
		bodies := make([][]byte, count)
		for i := range count {
			bodies[i] = []byte{byte('a' + i), byte('0' + i%10)}
			items[i] = domain.ManifestItem{
				Path:      "batch/f" + string(rune('a'+i)) + ".txt",
				Size:      int64(len(bodies[i])),
				Hash:      domain.HashOf(bodies[i]),
				MediaType: "text/plain",
			}
		}
		plans, err := sp.PlanServerUpload(f.ctx, user.Owner, items)
		must(t, err)
		ids := make([]domain.ObjectID, 0, count+2)
		for i, p := range plans {
			k := strings.TrimPrefix(p.Upload.Signed.URL, "https://storage.example.test/")
			if _, err := f.blobs.Put(f.ctx, k, bytes.NewReader(bodies[i]), blob.PutOpts{
				Size: int64(len(bodies[i])), SHA256: sha256.Sum256(bodies[i]), ContentType: "text/plain",
			}); err != nil {
				t.Fatal(err)
			}
			ids = append(ids, p.Upload.ID)
		}
		// Include duplicate ObjectIDs to verify deduplication before Stat.
		ids = append(ids, ids[0], ids[1])

		done := make(chan error, 1)
		var views []domain.EntryView
		go func() {
			var cerr error
			views, cerr = sp.CommitEntryUploads(f.ctx, user.Owner, ids)
			done <- cerr
		}()

		// Wait until at least 2 workers enter Stat concurrently, then release all.
		<-pb.entered
		<-pb.entered
		close(pb.release)

		if err := <-done; err != nil {
			t.Fatalf("CommitEntryUploads parallel: %v", err)
		}
		if len(views) != len(ids) {
			t.Fatalf("views = %d, want %d", len(views), len(ids))
		}
		if got := pb.statCalls.Load(); got != count {
			t.Fatalf("Stat calls = %d, want %d (deduplicated)", got, count)
		}
		if peak := pb.maxInFlight.Load(); peak < 2 || peak > 8 {
			t.Fatalf("peak Stat concurrency = %d, want in [2, 8]", peak)
		}

		// Failure on one pending object cancels sibling in-flight observations.
		errItems := []domain.ManifestItem{
			{Path: "err/a.txt", Size: 2, Hash: domain.HashOf([]byte("aa")), MediaType: "text/plain"},
			{Path: "err/b.txt", Size: 2, Hash: domain.HashOf([]byte("bb")), MediaType: "text/plain"},
			{Path: "err/c.txt", Size: 2, Hash: domain.HashOf([]byte("cc")), MediaType: "text/plain"},
		}
		errPlans, err := sp.PlanServerUpload(f.ctx, user.Owner, errItems)
		must(t, err)
		failKey := strings.TrimPrefix(errPlans[2].Upload.Signed.URL, "https://storage.example.test/")
		failWait := make(chan struct{}, 2)
		pb2 := &parallelStatBlobs{
			directTestBlobs: &directTestBlobs{testBlobs: f.blobs},
			entered:         failWait,
			release:         make(chan struct{}),
			failKey:         failKey,
			failWait:        failWait,
		}
		sp2 := app.NewSpace(f.db, f.bind, pb2, f.clock, f.cfg, []byte("k"), time.Minute)
		_, cerr := sp2.CommitEntryUploads(f.ctx, user.Owner, []domain.ObjectID{
			errPlans[0].Upload.ID, errPlans[1].Upload.ID, errPlans[2].Upload.ID,
		})
		if cerr == nil || !strings.Contains(cerr.Error(), "injected stat failure") {
			t.Fatalf("CommitEntryUploads error = %v, want injected stat failure", cerr)
		}
		if pb2.canceled.Load() == 0 {
			t.Fatal("expected sibling in-flight Stat calls to observe cancellation")
		}

		// Already-cancelled ctx must return context.Canceled and never observe nil entries.
		canceledCtx, cancel := context.WithCancel(f.ctx)
		cancel()
		if _, err := sp2.CommitEntryUploads(canceledCtx, user.Owner, []domain.ObjectID{
			errPlans[0].Upload.ID, errPlans[1].Upload.ID,
		}); !errors.Is(err, context.Canceled) {
			t.Fatalf("CommitEntryUploads with cancelled ctx = %v, want context.Canceled", err)
		}
	})
}

func TestSaveReader(t *testing.T) {
	t.Parallel()
	runStore(t, func(t *testing.T, f *fx) {
		sp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, f.cfg, []byte("k"), time.Minute)
		dir := path(t, "Downloads")

		// Unique mode auto-renames collisions and stores exact bytes.
		v1, err := sp.SaveReader(f.ctx, user.Owner, dir, "report.txt", strings.NewReader("first"), 5, 1024, "text/plain", true)
		must(t, err)
		v2, err := sp.SaveReader(f.ctx, user.Owner, dir, "report.txt", strings.NewReader("second"), 6, 1024, "text/plain", true)
		must(t, err)
		if v1.Path.String() != "Downloads/report.txt" || v2.Path.String() != "Downloads/report (1).txt" {
			t.Fatalf("unique paths = %q, %q", v1.Path, v2.Path)
		}

		// Overwrite mode preserves FileID and bumps Version.
		v3, err := sp.SaveReader(f.ctx, user.Owner, dir, "report.txt", strings.NewReader("replaced"), -1, 1024, "text/plain", false)
		must(t, err)
		if v3.FileID != v1.FileID || v3.Version != v1.Version+1 || v3.Size != 8 {
			t.Fatalf("overwrite view = %+v, want fileID=%s version=%d size=8", v3, v1.FileID, v1.Version+1)
		}

		// Expected size mismatch returns domain.ErrVersionConflict without publishing.
		_, err = sp.SaveReader(f.ctx, user.Owner, dir, "short.txt", strings.NewReader("tiny"), 10, 1024, "text/plain", true)
		if !errors.Is(err, domain.ErrVersionConflict) {
			t.Fatalf("size mismatch err = %v, want domain.ErrVersionConflict", err)
		}
		if _, err := sp.Stat(f.ctx, user.Owner, path(t, "Downloads/short.txt")); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("truncated file unexpectedly published: %v", err)
		}

		// Limit exceeded returns domain.ErrTooLarge without publishing.
		_, err = sp.SaveReader(f.ctx, user.Owner, dir, "big.bin", bytes.NewReader(bytes.Repeat([]byte("x"), 21)), -1, 20, "application/octet-stream", true)
		if !errors.Is(err, domain.ErrTooLarge) {
			t.Fatalf("over-limit err = %v, want domain.ErrTooLarge", err)
		}
		if _, err := sp.Stat(f.ctx, user.Owner, path(t, "Downloads/big.bin")); !errors.Is(err, domain.ErrNotFound) {
			t.Fatalf("over-limit file unexpectedly published: %v", err)
		}

		// Empty reader publishes a 0-byte entry cleanly.
		vEmpty, err := sp.SaveReader(f.ctx, user.Owner, dir, "empty.txt", bytes.NewReader(nil), 0, 1024, "text/plain", true)
		must(t, err)
		if vEmpty.Size != 0 || vEmpty.Path.String() != "Downloads/empty.txt" {
			t.Fatalf("empty view = %+v", vEmpty)
		}

		// Payload exceeding spoolMemCap (4 MiB) spills to temp file and reads back intact.
		bigCfg, err := app.DeploymentConfig(8<<20, 15*time.Minute)
		must(t, err)
		bigSp := app.NewSpace(f.db, f.bind, f.blobs, f.clock, bigCfg, []byte("k"), time.Minute)
		large := bytes.Repeat([]byte("0123456789abcdef"), (4<<20)/16+4)
		vLarge, err := bigSp.SaveReader(f.ctx, user.Owner, dir, "spilled.bin", bytes.NewReader(large), int64(len(large)), 8<<20, "application/octet-stream", true)
		must(t, err)
		if vLarge.Size != int64(len(large)) {
			t.Fatalf("spilled size = %d, want %d", vLarge.Size, len(large))
		}
		_, rc, err := bigSp.Read(f.ctx, user.Owner, vLarge.Path, 0, -1)
		must(t, err)
		got, err := io.ReadAll(rc)
		must(t, rc.Close())
		must(t, err)
		if !bytes.Equal(got, large) {
			t.Fatalf("spilled content mismatch (len=%d)", len(got))
		}
	})
}
