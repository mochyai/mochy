//go:build darwin || linux

package app_test

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/execenv"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/testkit"
	"github.com/mochyai/mochy/internal/toolrt"
	"github.com/mochyai/mochy/internal/tools/app"
	"github.com/mochyai/mochy/internal/tools/domain"
)

var paths = map[string]bool{"stream": true, "batch": false}

func runCloud(t *testing.T, cat *app.Catalog, name, args string, w execenv.World, emit toolrt.Emitter) toolrt.Outcome {
	t.Helper()
	o, err := cat.Execute(t.Context(), cloudCall(name, args, w, emit, nil))
	if err != nil {
		t.Fatalf("%s %s: %v", name, args, err)
	}
	return o
}

func decodeOut[T any](t *testing.T, o toolrt.Outcome) T {
	t.Helper()
	var v T
	if o.IsError {
		t.Fatalf("error result: %s", text(o))
	}
	if err := json.Unmarshal([]byte(text(o)), &v); err != nil {
		t.Fatalf("result %q: %v", text(o), err)
	}
	return v
}

func copyOut(t *testing.T, cat *app.Catalog, f *memFS, args string) app.CopyOutput {
	t.Helper()
	return decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, args, memWorld{f}, nil))
}

func bigTree(n int) map[string]string {
	files := make(map[string]string, n)
	for i := range n {
		files[fmt.Sprintf("/root/proj/d%d/f%d.txt", i%17, i)] = fmt.Sprintf("content-%d", i)
	}
	return files
}

func TestPushDirectoryIncremental(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			cat := cloudCatalog(t, space, 1<<20)
			f := newMemFS(trees, map[string]string{"/root/proj/a.txt": "aaa", "/root/proj/src/main.go": "package main"})
			if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.New != 2 || out.Dest != "space:/proj" ||
				string(space.data["proj/src/main.go"]) != "package main" {
				t.Fatalf("fresh push = %+v, %v", out, space.data)
			}
			if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.Unchanged != 2 || out.New+out.Updated != 0 {
				t.Fatalf("second push = %+v", out)
			}
			f.files["/root/proj/a.txt"] = []byte("bbb")
			if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.Updated != 1 || out.Unchanged != 1 {
				t.Fatalf("same-size change = %+v", out)
			}
		})
	}
}

func TestStreamPush_SkipsSymlinks(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			f := newMemFS(trees, map[string]string{"/root/proj/a.txt": "aaa"})
			f.links["/root/proj/link"] = "/etc/passwd"
			out := copyOut(t, cloudCatalog(t, space, 1<<20), f, `{"source":"/root/proj","dest":"space:/proj"}`)
			if out.New != 1 || len(space.data) != 1 {
				t.Fatalf("a symbolic link was uploaded: %+v %v", out, space.data)
			}
		})
	}
}

func TestStreamPush_RejectsTraversalEntries(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	writeEntry(tw, "proj/ok.txt", []byte("ok"))
	writeEntry(tw, "proj/../../escape.txt", []byte("evil"))
	writeEntry(tw, "/abs/evil.txt", []byte("evil"))
	writeEntry(tw, "../outside.txt", []byte("evil"))
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	f := newMemFS(true, map[string]string{"/root/proj/ok.txt": "ok"})
	f.rawArchive = buf.Bytes()
	space := newMemSpace()
	out := copyOut(t, cloudCatalog(t, space, 1<<20), f, `{"source":"/root/proj","dest":"space:/proj"}`)
	if out.New != 1 || len(space.data) != 1 || space.data["proj/ok.txt"] == nil {
		t.Fatalf("only ok.txt may upload: %+v %v", out, space.data)
	}
}

func TestStreamPush_FileTooLarge(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			f := newMemFS(trees, map[string]string{"/root/proj/big.bin": strings.Repeat("x", 2048)})
			o := runCloud(t, cloudCatalog(t, newMemSpace(), 1024), domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, nil)
			if !o.IsError || !strings.Contains(text(o), "file too large") {
				t.Fatalf("want too large, got %q", text(o))
			}
		})
	}
}

func TestStreamPush_SingleFileAndDirectoryDest(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			f := newMemFS(trees, map[string]string{"/cloud/reports/q1.csv": "a,b", "/root/one.txt": "1"})
			cat := cloudCatalog(t, space, 1<<20)
			if out := copyOut(t, cat, f, `{"source":"/cloud/reports","dest":"space:/reports"}`); out.Dest != "space:/reports" || string(space.data["reports/q1.csv"]) != "a,b" {
				t.Fatalf("out=%+v keys=%v", out, space.data)
			}
			if out := copyOut(t, cat, f, `{"source":"/root/one.txt","dest":"space:/"}`); out.Dest != "space:/one.txt" || string(space.data["one.txt"]) != "1" {
				t.Fatalf("single file out=%+v keys=%v", out, space.data)
			}
			if out := copyOut(t, cat, f, `{"source":"/root/one.txt","dest":"space:/one.txt"}`); out.Unchanged != 1 || out.New+out.Updated != 0 {
				t.Fatalf("single file again = %+v, want unchanged", out)
			}
		})
	}
}

func TestCloudUnsafePath(t *testing.T) {
	t.Parallel()
	cat := cloudCatalog(t, newMemSpace(), 1<<20)
	f := newMemFS(true, nil)
	for _, args := range []string{
		`{"source":"space:/a/../b","dest":"/w"}`,
		`{"source":"/root/a.txt","dest":"space:/a/../b"}`,
	} {
		if o := runCloud(t, cat, domain.ToolCopy, args, memWorld{f}, nil); !o.IsError {
			t.Fatalf("Copy %s succeeded, want error", args)
		}
	}
}

func TestStreamPush_UploadErrorIsReported(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			space.putErr = errors.New("s3 down")
			o := runCloud(t, cloudCatalog(t, space, 1<<20), domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`,
				memWorld{newMemFS(trees, bigTree(100))}, nil)
			if !o.IsError || !strings.Contains(text(o), "s3 down") {
				t.Fatalf("want the upload error, got %q", text(o))
			}
		})
	}
}

func TestStreamPush_HardLinksUploadedAsCopies(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Name: "proj/", Typeflag: tar.TypeDir})
	writeEntry(tw, "proj/a.txt", []byte("shared"))
	_ = tw.WriteHeader(&tar.Header{Name: "proj/sub/b.txt", Typeflag: tar.TypeLink, Linkname: "proj/a.txt"})
	_ = tw.WriteHeader(&tar.Header{Name: "proj/dangling", Typeflag: tar.TypeLink, Linkname: "elsewhere/x"})
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	f := newMemFS(true, map[string]string{"/root/proj/a.txt": "shared"})
	f.rawArchive = buf.Bytes()
	space := newMemSpace()
	cat := cloudCatalog(t, space, 1<<20)
	if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.New != 2 || string(space.data["proj/sub/b.txt"]) != "shared" {
		t.Fatalf("out=%+v keys=%v", out, space.data)
	}
	if _, ok := space.data["proj/dangling"]; ok {
		t.Fatal("a link to a file outside the archive was uploaded")
	}
	if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.Unchanged != 2 || out.New+out.Updated != 0 {
		t.Fatalf("re-push = %+v", out)
	}
}

func TestPullPlacesAndSkips(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			space.seed("docs/a.md", "a")
			space.seed("docs/sub/b.md", "bb")
			space.seed("docs2/c.md", "c")
			cat := cloudCatalog(t, space, 1<<20)
			f := newMemFS(trees, nil)
			out := copyOut(t, cat, f, `{"source":"space:/docs","dest":"/w"}`)
			if out.New != 2 || out.Dest != "/w" {
				t.Fatalf("pull = %+v", out)
			}
			if got, _ := f.file("/w/sub/b.md"); got != "bb" {
				t.Fatalf("files = %v", f.files)
			}
			if _, ok := f.file("/w/c.md"); ok {
				t.Fatal("a sibling folder sharing the prefix was pulled")
			}
			if out := copyOut(t, cat, f, `{"source":"space:/docs","dest":"/w"}`); out.Unchanged != 2 || out.New+out.Updated != 0 {
				t.Fatalf("second pull = %+v", out)
			}
			if out := copyOut(t, cat, f, `{"source":"space:/docs/a.md","dest":"/cloud/"}`); out.New != 1 {
				t.Fatalf("single file pull = %+v", out)
			}
			if got, _ := f.file("/cloud/a.md"); got != "a" {
				t.Fatalf("single file landed at %v", f.files)
			}
		})
	}
}

func TestStreamPull_FetchErrorCountedNotFatal(t *testing.T) {
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			logs := testkit.CaptureLogs(t)
			space := newMemSpace()
			space.seed("ok.txt", "ok")
			space.seed("bad.txt", "bad")
			space.getErr["bad.txt"] = errUnavailable
			f := newMemFS(trees, nil)
			o := runCloud(t, cloudCatalog(t, space, 1<<20), domain.ToolCopy, `{"source":"space:/","dest":"/cloud"}`, memWorld{f}, nil)
			out := decodeOut[app.CopyOutput](t, o)
			if out.New != 1 || out.Errors != 1 || !o.Failed {
				t.Fatalf("out = %+v failed %v", out, o.Failed)
			}
			if _, ok := f.file("/cloud/ok.txt"); !ok {
				t.Fatal("ok.txt missing")
			}
			if got := logs.String(); strings.Count(got, "tools: Copy skipped a file") != 1 ||
				!strings.Contains(got, "path=bad.txt") || !strings.Contains(got, "err=503") {
				t.Fatalf("log = %q, want the skipped file and why", got)
			}
		})
	}
}

func TestStreamPull_OversizedObjectCountedAsError(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			space.seed("big.bin", strings.Repeat("x", 4096))
			space.seed("small.txt", "s")
			out := copyOut(t, cloudCatalog(t, space, 1024), newMemFS(trees, nil), `{"source":"space:/","dest":"/cloud"}`)
			if out.New != 1 || out.Errors != 1 || space.gets.Load() != 1 {
				t.Fatalf("out=%+v gets=%d", out, space.gets.Load())
			}
		})
	}
}

func TestPullWriteFailureFails(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			space.seed("a.txt", "a")
			f := newMemFS(trees, nil)
			f.extractErr, f.writeErr = errors.New("disk full"), errors.New("disk full")
			o := runCloud(t, cloudCatalog(t, space, 1<<20), domain.ToolCopy, `{"source":"space:/","dest":"/cloud"}`, memWorld{f}, nil)
			if !o.IsError || !strings.Contains(text(o), "disk full") {
				t.Fatalf("want the write error, got %q", text(o))
			}
		})
	}
}

func TestPullNothingSkipsWorld(t *testing.T) {
	t.Parallel()
	f := newMemFS(true, nil)
	out := copyOut(t, cloudCatalog(t, newMemSpace(), 1<<20), f, `{"source":"space:/","dest":"/cloud"}`)
	if out.Dest != "/cloud" || f.walks.Load()+f.extracts.Load() != 0 {
		t.Fatalf("out=%+v walks=%d extracts=%d", out, f.walks.Load(), f.extracts.Load())
	}
}

func TestCloudPullBackgroundOutcome(t *testing.T) {
	for name, trees := range paths {
		for _, c := range []struct {
			name     string
			failures int
			want     execdomain.Status
		}{{"success", 0, execdomain.Completed}, {"partial-failure", 1, execdomain.Failed}, {"all-failed", 2, execdomain.Failed}} {
			t.Run(name+"/"+c.name, func(t *testing.T) {
				space := newMemSpace()
				space.seed("a.txt", "aaa")
				space.seed("b.txt", "bbb")
				for _, k := range []string{"a.txt", "b.txt"}[:c.failures] {
					space.getErr[k] = errUnavailable
				}
				o := runCloud(t, cloudCatalog(t, space, 1<<20), domain.ToolCopy, `{"source":"space:/","dest":"/cloud"}`, memWorld{newMemFS(trees, nil)}, nil)
				out := decodeOut[app.CopyOutput](t, o)
				if out.Errors != c.failures || out.New != 2-c.failures {
					t.Fatalf("lost the partial result: %+v", out)
				}
				if got := app.CallOutcome(o).Status; got != c.want {
					t.Fatalf("status %s, want %s", got, c.want)
				}
			})
		}
		t.Run(name+"/cancelled", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := testkit.CaptureLogs(t)
				space := newMemSpace()
				space.seed("a.txt", "aaa")
				space.read = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
				cat := cloudCatalog(t, space, 1<<20)
				inv := cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":true}`, memWorld{newMemFS(trees, nil)}, nil, make(chan struct{}))
				o, err := cat.Execute(t.Context(), inv)
				if err != nil || o.Deferred == nil {
					t.Fatalf("not started in the background: %+v, %v", o, err)
				}
				actx, stop := context.WithCancelCause(t.Context())
				stop(execdomain.ErrStopped)
				r, err := cat.AwaitCall(actx, awaitScope(inv.Scope), *o.Deferred, &recorder{})
				if err != nil || app.CallOutcome(r).Status != execdomain.Cancelled {
					t.Fatalf("stopped pull %+v, %v; want cancelled", r, err)
				}
				synctest.Wait()
				if got := logs.String(); strings.Contains(got, "skipped a file") {
					t.Fatalf("a stopped read was logged as a skipped file: %s", got)
				}
			})
		})
		t.Run(name+"/timed_out", func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				logs := testkit.CaptureLogs(t)
				space := newMemSpace()
				space.seed("a.txt", "aaa")
				space.read = func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }
				ctx, cancel := context.WithTimeout(t.Context(), time.Second)
				defer cancel()
				_, err := cloudCatalog(t, space, 1<<20).Execute(ctx,
					cloudCall(domain.ToolCopy, `{"source":"space:/","dest":"/cloud"}`, memWorld{newMemFS(trees, nil)}, nil, nil))
				if !errors.Is(err, context.DeadlineExceeded) {
					t.Fatalf("err = %v, want the deadline", err)
				}
				synctest.Wait()
				if got := logs.String(); strings.Contains(got, "skipped a file") {
					t.Fatalf("a read cut short by the deadline was logged as a skipped file: %s", got)
				}
			})
		})
	}
}

func TestCloudTransfersStartInBackground(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	space.seed("a.txt", "a")
	cat := cloudCatalog(t, space, 1<<20)
	f := newMemFS(true, map[string]string{"/root/x.txt": "x"})
	for _, args := range []string{
		`{"source":"space:/","dest":"/cloud","run_in_background":true}`,
		`{"source":"/root/x.txt","dest":"space:/x.txt","run_in_background":true}`,
	} {
		inv := cloudCall(domain.ToolCopy, args, memWorld{f}, nil, make(chan struct{}))
		o, err := cat.Execute(t.Context(), inv)
		if err != nil || o.Deferred == nil || text(o) != domain.Receipt(domain.Started, inv.Exec, domain.AutoBackgroundAfter) {
			t.Fatalf("Copy %s: %q, %v; want the started receipt", args, text(o), err)
		}
		r, err := cat.AwaitCall(t.Context(), awaitScope(inv.Scope), *o.Deferred, &recorder{})
		if err != nil || r.IsError || !strings.Contains(text(r), `"new":1`) {
			t.Fatalf("Copy background result %q, %v", text(r), err)
		}
	}
	o := runCloud(t, cat, domain.ToolCopy, `{"source":"space:/","dest":"/cloud","run_in_background":false}`, memWorld{f}, nil)
	if o.Deferred != nil || o.IsError {
		t.Fatalf("foreground copy: %+v", o)
	}
}

func TestSplitBatches(t *testing.T) {
	t.Parallel()
	size := func(n int64) int64 { return n }
	for _, tc := range []struct {
		in   []int64
		want string
	}{
		{nil, "[]"},
		{[]int64{1, 2, 3}, "[[1 2 3]]"},
		{[]int64{domain.BatchBytes, 1}, "[[8388608] [1]]"},
		{[]int64{domain.BatchBytes - 1, 1, 1}, "[[8388607 1] [1]]"},
		{[]int64{1, 3 * domain.BatchBytes, 1}, "[[1] [25165824] [1]]"},
		{[]int64{0, 0, 0}, "[[0 0 0]]"},
	} {
		if got := fmt.Sprint(domain.SplitBatches(tc.in, size)); got != tc.want {
			t.Errorf("SplitBatches(%v) = %s, want %s", tc.in, got, tc.want)
		}
	}
}

func TestBatchPush_ReadsEachFileOnce(t *testing.T) {
	t.Parallel()
	files := map[string]string{"/root/proj/same.txt": "same"}
	for i := range 50 {
		files[fmt.Sprintf("/root/proj/d%d/f%d.txt", i%5, i)] = fmt.Sprintf("content-%d", i)
	}
	space := newMemSpace()
	space.seed("proj/same.txt", "same")
	cat := cloudCatalog(t, space, 1<<20)
	f := newMemFS(false, files)
	if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.New != 50 || out.Unchanged != 1 {
		t.Fatalf("push = %+v", out)
	}
	if n := f.reads.Load(); n != 50 {
		t.Fatalf("%d reads for 50 changed/new files (1 unchanged skipped)", n)
	}
	space.puts.Store(0)
	if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.Unchanged != 51 || space.puts.Load() != 0 || f.reads.Load() != 50 {
		t.Fatalf("re-push = %+v, %d puts, %d reads", out, space.puts.Load(), f.reads.Load())
	}
}

func TestBatchListingOverBudgetFails(t *testing.T) {
	t.Parallel()
	files := make(map[string]string, 70000)
	for i := range 70000 {
		files[fmt.Sprintf("/root/many/d%d/file-with-a-long-name-%06d.txt", i%100, i)] = "x"
	}
	space := newMemSpace()
	o := runCloud(t, cloudCatalog(t, space, 1<<20), domain.ToolCopy, `{"source":"/root/many","dest":"space:/many"}`,
		memWorld{newMemFS(false, files)}, nil)
	if !o.IsError || !strings.Contains(text(o), "too many files") || space.puts.Load() != 0 {
		t.Fatalf("got %q, %d puts", text(o), space.puts.Load())
	}
}

func TestBatchPush_SplitsLargeTransfers(t *testing.T) {
	t.Parallel()
	files := map[string]string{}
	for i := range 6 {
		files[fmt.Sprintf("/root/big/f%d.bin", i)] = strings.Repeat(fmt.Sprint(i), 3<<20)
	}
	space := newMemSpace()
	out := copyOut(t, cloudCatalog(t, space, 8<<20), newMemFS(false, files), `{"source":"/root/big","dest":"space:/big"}`)
	if out.New != 6 || len(space.data["big/f5.bin"]) != 3<<20 {
		t.Fatalf("push = %+v", out)
	}
}

func TestBatchPush_SingleFile(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	out := copyOut(t, cloudCatalog(t, space, 1<<20), newMemFS(false, map[string]string{"/root/one.txt": "hello"}), `{"source":"/root/one.txt","dest":"space:/docs/one.txt"}`)
	if out.New != 1 || out.Dest != "space:/docs/one.txt" || string(space.data["docs/one.txt"]) != "hello" {
		t.Fatalf("push = %+v %v", out, space.data)
	}
}

func TestBatchPull_WritesEveryFile(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	for i := range 30 {
		space.seed(fmt.Sprintf("d/f%d.txt", i), strings.Repeat("x", i))
	}
	f := newMemFS(false, nil)
	if out := copyOut(t, cloudCatalog(t, space, 1<<20), f, `{"source":"space:/d","dest":"/w"}`); out.New != 30 || f.writes.Load() != 30 {
		t.Fatalf("pull = %+v, %d writes", out, f.writes.Load())
	}
	if got, _ := f.file("/w/f29.txt"); len(got) != 29 {
		t.Fatalf("f29 = %q", got)
	}
}

func TestProgressReachesTotal(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			f := newMemFS(trees, map[string]string{"/root/proj/a.txt": "aaa", "/root/proj/src/b.txt": "bbbbb"})
			log := &progressLog{}
			cat := cloudCatalog(t, newMemSpace(), 1<<20)
			decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, log))
			if got := log.last(t); got != (toolProgress{Done: 2, Total: 2, Bytes: 8, TotalBytes: 8}) {
				t.Fatalf("final push progress = %+v", got)
			}
			if first := log.got[0]; first.Done != 0 || first.Total != 2 {
				t.Fatalf("first report = %+v, want 0/2", first)
			}
			log.monotonic(t)

			space := newMemSpace()
			space.seed("same.txt", "same")
			space.seed("new.txt", "new!")
			space.seed("bad.txt", "bad")
			space.getErr["bad.txt"] = errUnavailable
			log = &progressLog{}
			pf := newMemFS(trees, map[string]string{"/cloud/same.txt": "same"})
			out := decodeOut[app.CopyOutput](t, runCloud(t, cloudCatalog(t, space, 1<<20), domain.ToolCopy, `{"source":"space:/","dest":"/cloud"}`, memWorld{pf}, log))
			if out.Unchanged != 1 || out.New != 1 || out.Errors != 1 {
				t.Fatalf("pull = %+v", out)
			}
			if got := log.last(t); got != (toolProgress{Done: 3, Total: 3, Bytes: 11, TotalBytes: 11}) {
				t.Fatalf("final pull progress = %+v", got)
			}
			log.monotonic(t)
		})
	}
}

func TestProgressEdges(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	cat := cloudCatalog(t, space, 1<<20)
	f := newMemFS(true, bigTree(40))
	copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`)
	log := &progressLog{}
	decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, log))
	if got := log.last(t); got.Done != 40 || got.Total != 40 {
		t.Fatalf("unchanged push = %+v", got)
	}

	log = &progressLog{}
	one := newMemFS(true, map[string]string{"/root/one.txt": "hello"})
	decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"/root/one.txt","dest":"space:/one.txt"}`, memWorld{one}, log))
	if got := log.last(t); got != (toolProgress{Done: 1, Total: 1, Bytes: 5, TotalBytes: 5}) {
		t.Fatalf("single file = %+v", got)
	}

	log = &progressLog{}
	decodeOut[app.CopyOutput](t, runCloud(t, cloudCatalog(t, newMemSpace(), 1<<20), domain.ToolCopy, `{"source":"space:/","dest":"/cloud"}`, memWorld{newMemFS(true, nil)}, log))
	if len(log.got) != 0 {
		t.Fatalf("an empty pull reported %+v", log.got)
	}

	down := newMemSpace()
	down.putErr = errors.New("s3 down")
	log = &progressLog{}
	o := runCloud(t, cloudCatalog(t, down, 1<<20), domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`,
		memWorld{newMemFS(true, map[string]string{"/root/proj/a.txt": "a"})}, log)
	if !o.IsError || log.last(t) != (toolProgress{Total: 1, TotalBytes: 1}) {
		t.Fatalf("failed upload: %q, last %+v", text(o), log.last(t))
	}

	log = &progressLog{fail: errors.New("stream gone")}
	if out := copyOut(t, cloudCatalog(t, newMemSpace(), 1<<20), newMemFS(true, map[string]string{"/root/p/a": "a"}), `{"source":"/root/p","dest":"space:/p"}`); out.New != 1 {
		t.Fatalf("push with a failing emitter = %+v", out)
	}
}

func TestProgress_ThrottlesLargeTransfers(t *testing.T) {
	t.Parallel()
	log := &progressLog{}
	decodeOut[app.CopyOutput](t, runCloud(t, cloudCatalog(t, newMemSpace(), 1<<20), domain.ToolCopy,
		`{"source":"/root/proj","dest":"space:/proj"}`, memWorld{newMemFS(true, bigTree(2000))}, log))
	if got := log.last(t); got.Done != 2000 || got.Total != 2000 {
		t.Fatalf("final = %+v", got)
	}
	if n := len(log.got); n > 20 {
		t.Fatalf("%d reports for 2000 files", n)
	}
}

func TestFileInfoAndDownloadLinkTools(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	space.seed("test.txt", "content")
	cat, err := app.RegisterTools(t.Context(), app.Deps{Clock: wallClock{}},
		app.GeneralTools(app.GeneralDeps{CloudSpace: space, Clock: fixedClock{}, MaxFileSize: 1 << 20}))
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"space:/test.txt", "test.txt"} {
		got := text(runCloud(t, cat, domain.ToolFileDownloadLink, `{"path":"`+p+`"}`, nil, nil))
		if got != `{"path":"space:/test.txt","url":"https://signed.url/test.txt","expires_in":3600}` {
			t.Fatalf("download link for %s = %q", p, got)
		}
		info := text(runCloud(t, cat, domain.ToolFileInfo, `{"path":"`+p+`"}`, nil, nil))
		if want := `{"path":"space:/test.txt","size":7,"content_type":"text/plain","mod_time":"2025-01-01T00:00:00Z"}`; info != want {
			t.Fatalf("info = %s, want %s", info, want)
		}
	}
	// Unsafe path and directory refused cleanly.
	if o := runCloud(t, cat, domain.ToolFileDownloadLink, `{"path":"space:/../secret/file"}`, nil, nil); !o.IsError {
		t.Fatalf("unsafe path succeeded: %q", text(o))
	}
	if o := runCloud(t, cat, domain.ToolFileInfo, `{"path":"space:/dir/"}`, nil, nil); !o.IsError {
		t.Fatalf("dir path succeeded: %q", text(o))
	}
}

type rootFSWorld struct{ fs execenv.FS }

func (w rootFSWorld) Capabilities() execenv.Capabilities { return execenv.Capabilities{FS: true} }
func (w rootFSWorld) FS() execenv.FS                     { return w.fs }
func (w rootFSWorld) Process() execenv.Process           { return nil }
func (w rootFSWorld) Ref() execenv.Ref                   { return execenv.Ref{Provider: "root", Handle: "w"} }

func TestCloudPushFailsOnUnreadableSubdir(t *testing.T) {
	t.Parallel()
	if os.Geteuid() == 0 {
		return
	}
	space := newMemSpace()
	dir := t.TempDir()
	okFile := filepath.Join(dir, "src", "ok.txt")
	lockedDir := filepath.Join(dir, "src", "locked")
	if err := os.MkdirAll(lockedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(okFile, []byte("ok"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(lockedDir, "secret.txt"), []byte("s"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(lockedDir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(lockedDir, 0o755); err != nil {
			t.Errorf("restore perms: %v", err)
		}
	})
	fsys, err := execenv.NewRootFS(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := rootFSWorld{fs: fsys}
	cat := cloudCatalog(t, space, 1<<20)
	o := runCloud(t, cat, domain.ToolCopy, `{"source":"src","dest":"space:/src"}`, w, nil)
	if !o.IsError {
		t.Fatalf("Copy succeeded despite unreadable subdir: %q", text(o))
	}
}

func TestBatchPush_IncrementalSkipsUnchangedReads(t *testing.T) {
	t.Parallel()
	const maxFile = 1 << 20
	space := newMemSpace()
	cat := cloudCatalog(t, space, maxFile)
	f := newMemFS(false, bigTree(200))
	if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.New != 200 {
		t.Fatalf("initial push = %+v", out)
	}
	f.mu.Lock()
	f.files["/root/proj/d0/f0.txt"] = []byte("modified-0")
	f.mu.Unlock()
	f.reads.Store(0)
	space.puts.Store(0)

	log := &progressLog{}
	out := decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, log))
	if got := f.lastWalkSpec(t).HashUpTo; got != maxFile {
		t.Fatalf("Walk HashUpTo = %d, want %d", got, maxFile)
	}
	if n := f.reads.Load(); n != 1 {
		t.Fatalf("reads = %d, want 1", n)
	}
	if out.New != 0 || out.Updated != 1 || out.Unchanged != 199 || space.puts.Load() != 1 {
		t.Fatalf("incremental push = %+v, puts=%d", out, space.puts.Load())
	}
	if got := log.last(t); got.Done != 200 || got.Total != 200 || got.Bytes != got.TotalBytes || got.TotalBytes == 0 {
		t.Fatalf("final progress = %+v, want 200/200 complete", got)
	}
	log.monotonic(t)
}

func TestBatchPush_AllUnchangedZeroReadsAndProgress(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	cat := cloudCatalog(t, space, 1<<20)
	f := newMemFS(false, bigTree(200))
	if out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`); out.New != 200 {
		t.Fatalf("initial push = %+v", out)
	}
	f.reads.Store(0)
	space.puts.Store(0)

	log := &progressLog{}
	out := decodeOut[app.CopyOutput](t, runCloud(t, cat, domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, log))
	if n := f.reads.Load(); n != 0 {
		t.Fatalf("reads = %d, want 0", n)
	}
	if space.puts.Load() != 0 || out.Unchanged != 200 || out.New != 0 || out.Updated != 0 {
		t.Fatalf("re-push = %+v, puts=%d", out, space.puts.Load())
	}
	if len(log.got) < 2 || log.got[0].Done != 0 || log.got[0].Total != 200 {
		t.Fatalf("initial progress = %+v, want 0/200", log.got)
	}
	if got := log.last(t); got.Done != 200 || got.Total != 200 || got.Bytes != got.TotalBytes || got.TotalBytes == 0 {
		t.Fatalf("final progress = %+v, want 200/200 complete", got)
	}
	log.monotonic(t)
}

func TestBatchPush_EmptyRemoteSkipsWalkHash(t *testing.T) {
	t.Parallel()
	space := newMemSpace()
	cat := cloudCatalog(t, space, 1<<20)
	f := newMemFS(false, bigTree(50))
	out := copyOut(t, cat, f, `{"source":"/root/proj","dest":"space:/proj"}`)
	if got := f.lastWalkSpec(t).HashUpTo; got != 0 {
		t.Fatalf("Walk HashUpTo = %d, want 0 for empty remote", got)
	}
	if out.New != 50 || out.Updated != 0 || out.Unchanged != 0 || f.reads.Load() != 50 || len(space.data) != 50 {
		t.Fatalf("push = %+v, reads=%d, stored=%d", out, f.reads.Load(), len(space.data))
	}
}

func TestBatchPush_UnhashedFallbackAndValidation(t *testing.T) {
	t.Parallel()
	t.Run("unhashed_walk_entries", func(t *testing.T) {
		space := newMemSpace()
		space.seed("proj/same.txt", "same")
		space.seed("proj/changed.txt", "old")
		space.seed("proj/hashed.txt", "keep")
		f := newMemFS(false, map[string]string{
			"/root/proj/same.txt":    "same",
			"/root/proj/changed.txt": "new!",
			"/root/proj/hashed.txt":  "keep",
		})
		f.omitHash = map[string]bool{"same.txt": true, "changed.txt": true}
		out := copyOut(t, cloudCatalog(t, space, 1<<20), f, `{"source":"/root/proj","dest":"space:/proj"}`)
		if out.Updated != 1 || out.Unchanged != 2 || out.New != 0 {
			t.Fatalf("push = %+v", out)
		}
		if f.reads.Load() != 2 || space.puts.Load() != 1 {
			t.Fatalf("reads=%d puts=%d, want 2 reads and 1 put", f.reads.Load(), space.puts.Load())
		}
		if got, _ := space.contentOf("proj/changed.txt"); got != "new!" {
			t.Fatalf("changed.txt = %q, want %q", got, "new!")
		}
	})

	t.Run("single_file_fallback", func(t *testing.T) {
		space := newMemSpace()
		space.seed("docs/one.txt", "same")
		cat := cloudCatalog(t, space, 1<<20)
		f := newMemFS(false, map[string]string{"/root/one.txt": "same"})
		if out := copyOut(t, cat, f, `{"source":"/root/one.txt","dest":"space:/docs/one.txt"}`); out.Unchanged != 1 || f.reads.Load() != 1 || space.puts.Load() != 0 {
			t.Fatalf("unchanged single file = %+v, reads=%d, puts=%d", out, f.reads.Load(), space.puts.Load())
		}
		f.files["/root/one.txt"] = []byte("diff")
		if out := copyOut(t, cat, f, `{"source":"/root/one.txt","dest":"space:/docs/one.txt"}`); out.Updated != 1 || space.puts.Load() != 1 {
			t.Fatalf("updated single file = %+v, puts=%d", out, space.puts.Load())
		}
	})

	t.Run("unhashed_read_error_not_swallowed", func(t *testing.T) {
		space := newMemSpace()
		space.seed("proj/bad.txt", "same")
		f := newMemFS(false, map[string]string{"/root/proj/bad.txt": "same"})
		f.omitHash = map[string]bool{"bad.txt": true}
		f.readErr = map[string]error{"/root/proj/bad.txt": errors.New("disk read error")}
		o := runCloud(t, cloudCatalog(t, space, 1<<20), domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, nil)
		if !o.IsError || !strings.Contains(text(o), "disk read error") {
			t.Fatalf("want read error, got %q", text(o))
		}
	})

	t.Run("oversize_rejected_even_when_matching_remote", func(t *testing.T) {
		big := strings.Repeat("x", 2048)
		space := newMemSpace()
		space.seed("proj/big.bin", big)
		f := newMemFS(false, map[string]string{"/root/proj/big.bin": big})
		o := runCloud(t, cloudCatalog(t, space, 1024), domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, nil)
		if !o.IsError || !strings.Contains(text(o), "file too large") || f.reads.Load() != 0 {
			t.Fatalf("got %q, reads=%d; want file too large before reading", text(o), f.reads.Load())
		}
	})

	t.Run("path_policy_rejected_even_when_unchanged", func(t *testing.T) {
		space := newMemSpace()
		space.seed("proj/ok.txt", "ok")
		space.seed("proj/secret.txt", "secret")
		f := newMemFS(false, map[string]string{
			"/root/proj/ok.txt":     "ok",
			"/root/proj/secret.txt": "secret",
		})
		pol := toolrt.AllowOnlyPaths(
			toolrt.PathRule{Space: toolrt.PathSpaceCloud, Prefix: "proj"},
			toolrt.PathRule{Space: toolrt.PathSpaceWorld, Prefix: "/root/proj"},
		)
		pol.DenyWrite = []toolrt.PathRule{
			{Space: toolrt.PathSpaceCloud, Prefix: "proj/secret.txt"},
		}
		inv := cloudCall(domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, nil, nil)
		inv.Scope.PathPolicy = pol
		o, err := cloudCatalog(t, space, 1<<20).Execute(t.Context(), inv)
		if err != nil {
			t.Fatalf("execute error: %v", err)
		}
		if !o.IsError || !errors.Is(o.Err, toolrt.ErrPathDenied) || f.reads.Load() != 0 {
			t.Fatalf("got %+v, reads=%d; want ErrPathDenied before reading", o, f.reads.Load())
		}
	})
}

func TestBatchPush_ConcurrentReadAndCancel(t *testing.T) {
	t.Parallel()
	t.Run("concurrent_reads_in_batch", func(t *testing.T) {
		const n = 4
		files := make(map[string]string, n)
		for i := range n {
			files[fmt.Sprintf("/root/proj/f%d.txt", i)] = fmt.Sprintf("body-%d", i)
		}
		f := newMemFS(false, files)
		var arrived atomic.Int32
		allArrived := make(chan struct{})
		f.onRead = func(ctx context.Context, _ string) error {
			if arrived.Add(1) == n {
				close(allArrived)
			}
			select {
			case <-allArrived:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		o, err := cloudCatalog(t, newMemSpace(), 1<<20).Execute(ctx,
			cloudCall(domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, nil, nil))
		if err != nil {
			t.Fatalf("execute error: %v", err)
		}
		out := decodeOut[app.CopyOutput](t, o)
		if out.New != n || f.reads.Load() != n {
			t.Fatalf("push = %+v, reads=%d, want %d", out, f.reads.Load(), n)
		}
	})

	t.Run("read_error_cancels_siblings_and_waits", func(t *testing.T) {
		files := map[string]string{
			"/root/proj/a.txt": "a",
			"/root/proj/b.txt": "b",
			"/root/proj/c.txt": "c",
			"/root/proj/d.txt": "d",
		}
		f := newMemFS(false, files)
		var inFlight, cancelled atomic.Int32
		entered := make(chan struct{}, 3)
		readBoom := errors.New("read boom")
		f.onRead = func(ctx context.Context, p string) error {
			if p == "/root/proj/d.txt" {
				for range 3 {
					select {
					case <-entered:
					case <-ctx.Done():
						return ctx.Err()
					}
				}
				return readBoom
			}
			inFlight.Add(1)
			defer inFlight.Add(-1)
			entered <- struct{}{}
			<-ctx.Done()
			cancelled.Add(1)
			return ctx.Err()
		}
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		o, err := cloudCatalog(t, newMemSpace(), 1<<20).Execute(ctx,
			cloudCall(domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, memWorld{f}, nil, nil))
		if err != nil {
			t.Fatalf("execute error: %v", err)
		}
		if !o.IsError || !strings.Contains(text(o), "read boom") {
			t.Fatalf("want read boom, got %q", text(o))
		}
		if got := cancelled.Load(); got != 3 {
			t.Fatalf("cancelled siblings = %d, want 3", got)
		}
		if got := inFlight.Load(); got != 0 {
			t.Fatalf("in-flight reads after return = %d, want 0", got)
		}
	})
}

func TestBatchPush_BatchReader(t *testing.T) {
	t.Parallel()
	t.Run("mixed_small_batched_large_concurrent", func(t *testing.T) {
		files := map[string]string{
			"/root/proj/s1.txt": "small-1",
			"/root/proj/s2.txt": "small-2",
			"/root/proj/s3.txt": "small-3",
			"/root/proj/l1.bin": strings.Repeat("A", 600<<10),
			"/root/proj/l2.bin": strings.Repeat("B", 600<<10),
		}
		br := newBatchReaderFS(files)
		var arrived atomic.Int32
		bothLarge := make(chan struct{})
		br.onRead = func(ctx context.Context, _ string) error {
			if arrived.Add(1) == 2 {
				close(bothLarge)
			}
			select {
			case <-bothLarge:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		space := newMemSpace()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		o, err := cloudCatalog(t, space, 2<<20).Execute(ctx,
			cloudCall(domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, batchReaderWorld{br}, nil, nil))
		if err != nil {
			t.Fatalf("execute: %v", err)
		}
		out := decodeOut[app.CopyOutput](t, o)
		if out.New != 5 || br.batchReads.Load() != 1 || br.batchFiles.Load() != 3 || br.reads.Load() != 2 {
			t.Fatalf("mixed push = %+v, batchReads=%d batchFiles=%d reads=%d",
				out, br.batchReads.Load(), br.batchFiles.Load(), br.reads.Load())
		}
		if got, _ := space.contentOf("proj/l2.bin"); len(got) != 600<<10 {
			t.Fatalf("l2.bin len = %d, want %d", len(got), 600<<10)
		}
	})

	t.Run("single_small_file_skips_batch_reader", func(t *testing.T) {
		br := newBatchReaderFS(map[string]string{"/root/proj/only.txt": "one"})
		space := newMemSpace()
		out := decodeOut[app.CopyOutput](t, runCloud(t, cloudCatalog(t, space, 1<<20),
			domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, batchReaderWorld{br}, nil))
		if out.New != 1 || br.batchReads.Load() != 0 || br.reads.Load() != 1 {
			t.Fatalf("single small = %+v, batchReads=%d reads=%d", out, br.batchReads.Load(), br.reads.Load())
		}
	})

	t.Run("grown_past_max_file_size_after_walk", func(t *testing.T) {
		const maxFile = 100 << 10
		br := newBatchReaderFS(map[string]string{
			"/root/proj/a.txt": "small",
			"/root/proj/b.txt": "small",
		})
		br.onBatch = func(_ context.Context, ts []execenv.Target) ([][]byte, error) {
			return [][]byte{[]byte("small"), bytes.Repeat([]byte("G"), maxFile+1)}, nil
		}
		space := newMemSpace()
		o := runCloud(t, cloudCatalog(t, space, maxFile),
			domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, batchReaderWorld{br}, nil)
		if !o.IsError || !strings.Contains(text(o), "file too large") {
			t.Fatalf("grown file got %q, want file too large", text(o))
		}
	})

	t.Run("version_conflict_fails_push", func(t *testing.T) {
		br := newBatchReaderFS(map[string]string{
			"/root/proj/a.txt": "a",
			"/root/proj/b.txt": "b",
		})
		br.batchErr = execenv.ErrVersionConflict
		space := newMemSpace()
		o := runCloud(t, cloudCatalog(t, space, 1<<20),
			domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, batchReaderWorld{br}, nil)
		if !o.IsError || !errors.Is(o.Err, execenv.ErrVersionConflict) || space.puts.Load() != 0 {
			t.Fatalf("conflict got %+v, puts=%d; want ErrVersionConflict", o, space.puts.Load())
		}
	})

	t.Run("batch_read_error_fails_cleanly", func(t *testing.T) {
		br := newBatchReaderFS(map[string]string{
			"/root/proj/a.txt": "a",
			"/root/proj/b.txt": "b",
		})
		br.readErr = map[string]error{"/root/proj/b.txt": errors.New("permission denied")}
		space := newMemSpace()
		o := runCloud(t, cloudCatalog(t, space, 1<<20),
			domain.ToolCopy, `{"source":"/root/proj","dest":"space:/proj"}`, batchReaderWorld{br}, nil)
		if !o.IsError || !strings.Contains(text(o), "permission denied") || space.puts.Load() != 0 {
			t.Fatalf("read err got %q, puts=%d; want permission denied", text(o), space.puts.Load())
		}
	})
}

func TestCloudToolsReadSpaceReferences(t *testing.T) {
	t.Parallel()
	for name, trees := range paths {
		t.Run(name, func(t *testing.T) {
			space := newMemSpace()
			space.seed("docs/a.txt", "a")
			cat := cloudCatalog(t, space, 1<<20)
			f := newMemFS(trees, map[string]string{"/root/out/x.txt": "x"})
			if out := copyOut(t, cat, f, `{"source":"space:/docs/a.txt","dest":"/w/"}`); out.New != 1 {
				t.Fatalf("pull of a space reference = %+v", out)
			}
			if got, _ := f.file("/w/a.txt"); got != "a" {
				t.Fatalf("pulled files = %v", f.files)
			}
			if out := copyOut(t, cat, f, `{"source":"/root/out","dest":"space:/out"}`); out.Dest != "space:/out" || string(space.data["out/x.txt"]) != "x" {
				t.Fatalf("push to a space reference = %+v, %v", out, space.data)
			}
			for _, args := range []string{
				`{"source":"space:/docs/%zz","dest":"/w"}`,
				`{"source":"/root/out","dest":"space://out"}`,
			} {
				if o := runCloud(t, cat, domain.ToolCopy, args, memWorld{f}, nil); !o.IsError || !strings.Contains(text(o), "malformed") {
					t.Fatalf("Copy %s = %q, want malformed refusal", args, text(o))
				}
			}
			if o := runCloud(t, cat, domain.ToolCopy, `{"source":"/root/out","dest":"spaec:/out"}`, memWorld{f}, nil); !o.IsError || !strings.Contains(text(o), "unknown resource URI scheme") {
				t.Fatalf("Copy unknown scheme = %q", text(o))
			}
			if o := runCloud(t, cat, domain.ToolCopy, `{"source":"files://docs","dest":"/w"}`, memWorld{f}, nil); !o.IsError || !strings.Contains(text(o), "space:/docs") {
				t.Fatalf("Copy retired files:// = %q", text(o))
			}
			for k := range space.data {
				if strings.HasPrefix(strings.ToLower(k), "space:") || strings.HasPrefix(k, "spaec:") {
					t.Fatalf("a folder named after the scheme was written: %v", space.data)
				}
			}
		})
	}
}
