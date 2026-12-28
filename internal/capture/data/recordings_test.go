package data_test

import (
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob"
	"github.com/mochyai/mochy/internal/blob/localfs"
	capturedata "github.com/mochyai/mochy/internal/capture/data"
	"github.com/mochyai/mochy/internal/capture/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

// recordings runs fn with a recording store on each engine over a fresh
// localfs blob root.
func recordings(t *testing.T, fn func(t *testing.T, s *capturedata.Recordings, db store.DB, b blob.Store)) {
	matrix.Run(t, []store.Migrations{capturedata.Migrations()}, func(t *testing.T, db store.DB) {
		b, err := localfs.New(localfs.Config{Root: t.TempDir(), BaseURL: "/blob"})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { b.Close() })
		fn(t, capturedata.NewRecordings(db, b), db, b)
	})
}

func blobKeys(t *testing.T, b blob.Store) []string {
	t.Helper()
	var keys []string
	for e, err := range b.List(context.Background(), "") {
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, e.Key)
	}
	slices.Sort(keys)
	return keys
}

func rowIDs(t *testing.T, db store.DB) []string {
	t.Helper()
	var ids []string
	must(t, "read rows", db.Read(context.Background(), func(_ context.Context, s store.Snapshot) error {
		rows, err := query.Of(s).Query(`SELECT id FROM capture_recordings ORDER BY started_at, id`)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return rows.Err()
	}))
	return ids
}

func row(id string, started time.Time) domain.Capture {
	return domain.Capture{ID: id, Source: "client", UserID: "alice", ThreadID: "tree", RunID: "run-" + id, StartedAt: started, Incomplete: []string{}}
}

func readBundle(t *testing.T, s *capturedata.Recordings, id string) domain.Bundle {
	t.Helper()
	body, err := s.Bundle(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	defer body.Close()
	z, err := gzip.NewReader(body)
	if err != nil {
		t.Fatal(err)
	}
	var b domain.Bundle
	if err := json.NewDecoder(z).Decode(&b); err != nil {
		t.Fatal(err)
	}
	return b
}

var day0 = time.Date(2026, 10, 7, 10, 0, 0, 0, time.UTC)

// One recording is one gzip bundle under v2/<UTC day>/ and one row.
func TestRecordingsPutWritesOneBlobAndOneRow(t *testing.T) {
	recordings(t, func(t *testing.T, s *capturedata.Recordings, db store.DB, b blob.Store) {
		events := []domain.Event{
			{ID: "late", Kind: "stream_chunk", Sequence: 2, At: day0.Add(time.Second), Body: []byte{0, 1, 2}},
			{ID: "early", Kind: "ui_action", Sequence: 9, At: day0},
			{ID: "tie", Kind: "stream_open", Sequence: 1, At: day0.Add(time.Second)},
		}
		c := row("one", day0)
		c.Title = "a\x00b"
		must(t, "put", s.Put(context.Background(), c, events))
		keys := blobKeys(t, b)
		if len(keys) != 1 || !strings.HasPrefix(keys[0], "v2/2026-10-07/") || !strings.HasSuffix(keys[0], ".json.gz") ||
			len(strings.TrimSuffix(path.Base(keys[0]), ".json.gz")) != 32 {
			t.Fatalf("blobs %v", keys)
		}
		if ids := rowIDs(t, db); len(ids) != 1 {
			t.Fatalf("rows %v", ids)
		}
		bd := readBundle(t, s, "one")
		if bd.SchemaVersion != domain.SchemaVersion || len(bd.Events) != 3 || bd.Events[0].ID != "early" || bd.Events[1].ID != "tie" ||
			bd.Events[2].ID != "late" || string(bd.Events[2].Body) != "\x00\x01\x02" {
			t.Fatalf("bundle %+v", bd)
		}
		rows, next, err := s.List(context.Background(), domain.CaptureQuery{})
		if err != nil || next != nil || len(rows) != 1 {
			t.Fatalf("list %v %v %v", rows, next, err)
		}
		if got := rows[0]; got.Title != "a�b" || got.EventCount != 3 || got.Bytes <= 0 || got.Incomplete == nil ||
			!got.StartedAt.Equal(day0) || got.UserID != "alice" || got.ThreadID != "tree" || got.RunID != "run-one" {
			t.Fatalf("row %+v", got)
		}
	})
}

// A repeated write replaces the recording but keeps what an admin wrote;
// the replaced bundle goes.
func TestRecordingsRepeatedPutKeepsAnnotation(t *testing.T) {
	recordings(t, func(t *testing.T, s *capturedata.Recordings, _ store.DB, b blob.Store) {
		ctx := context.Background()
		c := row("again", day0)
		must(t, "put", s.Put(ctx, c, []domain.Event{{ID: "a", At: day0}}))
		must(t, "annotate", s.Annotate(ctx, "again", "named", "notes", true))
		c.HasError, c.Incomplete = true, []string{domain.IncompleteTruncated}
		must(t, "put again", s.Put(ctx, c, []domain.Event{{ID: "a", At: day0}, {ID: "b", At: day0}}))
		must(t, "put same", s.Put(ctx, c, []domain.Event{{ID: "a", At: day0}, {ID: "b", At: day0}}))
		rows, _, err := s.List(ctx, domain.CaptureQuery{})
		if err != nil || len(rows) != 1 {
			t.Fatalf("list %v %v", rows, err)
		}
		got := rows[0]
		if got.Name != "named" || got.Notes != "notes" || !got.Regression || !got.HasError || got.EventCount != 2 ||
			fmt.Sprint(got.Incomplete) != "[truncated]" {
			t.Fatalf("row %+v", got)
		}
		if keys := blobKeys(t, b); len(keys) != 1 {
			t.Fatalf("blobs %v", keys)
		}
		if bd := readBundle(t, s, "again"); len(bd.Events) != 2 {
			t.Fatalf("bundle %+v", bd)
		}
	})
}

func TestRecordingsAnnotateUnknownIsNotFound(t *testing.T) {
	recordings(t, func(t *testing.T, s *capturedata.Recordings, _ store.DB, _ blob.Store) {
		if err := s.Annotate(context.Background(), "missing", "n", "", false); !errors.Is(err, domain.ErrCaptureNotFound) {
			t.Fatalf("got %v", err)
		}
		if _, err := s.Bundle(context.Background(), "missing"); !errors.Is(err, domain.ErrCaptureNotFound) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestRecordingsListFiltersAndPages(t *testing.T) {
	recordings(t, func(t *testing.T, s *capturedata.Recordings, _ store.DB, _ blob.Store) {
		ctx := context.Background()
		// Five client turns a minute apart, two sharing a start; one server call.
		for i, at := range []time.Duration{0, time.Minute, 2 * time.Minute, 2 * time.Minute, 3 * time.Minute} {
			c := row(fmt.Sprintf("c%d", i), day0.Add(at))
			c.Model = "m1"
			c.HasError = i == 1 || i == 3
			must(t, "put", s.Put(ctx, c, []domain.Event{{ID: "e", At: c.StartedAt}}))
		}
		server := domain.Capture{ID: "server:call", Source: "server", UserID: "bob", ThreadID: "other", RunID: "run-c1",
			StartedAt: day0.Add(time.Minute), Model: "m2"}
		must(t, "put server", s.Put(ctx, server, []domain.Event{{ID: "e", At: server.StartedAt}}))
		must(t, "annotate", s.Annotate(ctx, "c3", "", "", true))
		ids := func(q domain.CaptureQuery) string {
			t.Helper()
			rows, _, err := s.List(ctx, q)
			if err != nil {
				t.Fatal(err)
			}
			var out []string
			for _, r := range rows {
				out = append(out, r.ID)
			}
			return strings.Join(out, " ")
		}
		regression, notRegression := true, false
		for name, c := range map[string]struct {
			q    domain.CaptureQuery
			want string
		}{
			"newest first, ties by id": {domain.CaptureQuery{Source: "client"}, "c4 c2 c3 c1 c0"},
			"source":                   {domain.CaptureQuery{Source: "server"}, "server:call"},
			"run":                      {domain.CaptureQuery{RunID: "run-c1"}, "c1 server:call"},
			"run and user":             {domain.CaptureQuery{RunID: "run-c1", UserID: "bob"}, "server:call"},
			"thread":                   {domain.CaptureQuery{ThreadID: "other"}, "server:call"},
			"model":                    {domain.CaptureQuery{Model: "m2"}, "server:call"},
			"regression":               {domain.CaptureQuery{Regression: &regression}, "c3"},
			"not regression":           {domain.CaptureQuery{Regression: &notRegression, Source: "client"}, "c4 c2 c1 c0"},
			"from/to inclusive":        {domain.CaptureQuery{Source: "client", From: day0.Add(time.Minute), To: day0.Add(2 * time.Minute)}, "c2 c3 c1"},
			"errors only":              {domain.CaptureQuery{ErrorsOnly: true}, "c3 c1"},
			"errors only and model":    {domain.CaptureQuery{ErrorsOnly: true, Model: "m2"}, ""},
			"id is exact":              {domain.CaptureQuery{ID: "c2"}, "c2"},
			"id is not a prefix":       {domain.CaptureQuery{ID: "c"}, ""},
			"id with other filters":    {domain.CaptureQuery{ID: "c2", Source: "server"}, ""},
		} {
			if got := ids(c.q); got != c.want {
				t.Errorf("%s: %s, want %s", name, got, c.want)
			}
		}
		// Paging by two visits every row once, in order, ending without a cursor.
		var seen []string
		q := domain.CaptureQuery{Source: "client", Limit: 2}
		for pages := 0; ; pages++ {
			rows, next, err := s.List(ctx, q)
			if err != nil || pages > 3 {
				t.Fatalf("page %d: %v", pages, err)
			}
			for _, r := range rows {
				seen = append(seen, r.ID)
			}
			if next == nil {
				break
			}
			q.After = next
		}
		if got := strings.Join(seen, " "); got != "c4 c2 c3 c1 c0" {
			t.Fatalf("paged %s", got)
		}
	})
}

// Rows before the cutoff and bundles of whole UTC days before it go, rows
// or not; the rest stays. Two sweeps at once end the same, without errors.
func TestRecordingsSweepDeletesExpiredRowsAndDays(t *testing.T) {
	recordings(t, func(t *testing.T, s *capturedata.Recordings, db store.DB, b blob.Store) {
		ctx := context.Background()
		cutoff := day0 // 10:00 on 10-07
		for id, at := range map[string]time.Time{
			"old-day": cutoff.Add(-48 * time.Hour), "yesterday": cutoff.Add(-20 * time.Hour),
			"same-day-early": cutoff.Add(-time.Hour), "same-day-late": cutoff.Add(time.Hour), "tomorrow": cutoff.Add(24 * time.Hour),
		} {
			must(t, "put "+id, s.Put(ctx, row(id, at), []domain.Event{{ID: "e", At: at}}))
		}
		// A bundle written without its row (a crash between the writes).
		orphan := "v2/2026-10-05/orphan.json.gz"
		if _, err := b.Put(ctx, orphan, strings.NewReader("x"), blob.PutOpts{Size: 1, SHA256: sha("x")}); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		errs := make(chan error, 2)
		for range 2 {
			wg.Go(func() { errs <- s.Sweep(ctx, cutoff) })
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			must(t, "sweep", err)
		}
		if got := strings.Join(rowIDs(t, db), " "); got != "same-day-late tomorrow" {
			t.Fatalf("rows %s", got)
		}
		// The cutoff's own day keeps its bundles (an early one is now unlisted
		// and goes with its day); earlier days are gone, the orphan too.
		days := map[string]int{}
		for _, k := range blobKeys(t, b) {
			days[strings.Split(k, "/")[1]]++
		}
		if len(days) != 2 || days["2026-10-07"] != 2 || days["2026-10-08"] != 1 {
			t.Fatalf("blob days %v", days)
		}
		must(t, "repeated sweep", s.Sweep(ctx, cutoff))
	})
}

// Without a blob store nothing is written or read back; the list still is.
func TestRecordingsWithoutBlobs(t *testing.T) {
	matrix.Run(t, []store.Migrations{capturedata.Migrations()}, func(t *testing.T, db store.DB) {
		s := capturedata.NewRecordings(db, nil)
		if err := s.Put(context.Background(), row("x", day0), []domain.Event{{ID: "e", At: day0}}); err == nil {
			t.Fatal("put without blobs")
		}
		if rows, _, err := s.List(context.Background(), domain.CaptureQuery{}); err != nil || len(rows) != 0 {
			t.Fatalf("list %v %v", rows, err)
		}
		must(t, "sweep", s.Sweep(context.Background(), day0))
	})
}

func sha(s string) blob.SHA256 { return sha256.Sum256([]byte(s)) }

func TestRecordingsSweepBoundsListScan(t *testing.T) {
	recordings(t, func(t *testing.T, s *capturedata.Recordings, _ store.DB, b blob.Store) {
		ctx := context.Background()
		for i := range 6 {
			key := fmt.Sprintf("v2/2026-10-01/b%02d.json.gz", i)
			if _, err := b.Put(ctx, key, strings.NewReader("x"), blob.PutOpts{Size: 1, SHA256: sha("x")}); err != nil {
				t.Fatal(err)
			}
		}
		restore := capturedata.SetSweepLimitsForTest(3, 2)
		defer restore()

		must(t, "first bounded sweep", s.Sweep(ctx, day0))
		if left := len(blobKeys(t, b)); left != 4 {
			t.Fatalf("after first bounded sweep (maxDeletes=2): %d blobs left, want 4", left)
		}
		must(t, "second bounded sweep", s.Sweep(ctx, day0))
		if left := len(blobKeys(t, b)); left != 2 {
			t.Fatalf("after second bounded sweep: %d blobs left, want 2", left)
		}
		must(t, "third bounded sweep", s.Sweep(ctx, day0))
		if left := len(blobKeys(t, b)); left != 0 {
			t.Fatalf("after third bounded sweep: %d blobs left, want 0", left)
		}
	})
}
