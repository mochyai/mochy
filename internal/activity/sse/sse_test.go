package sse_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/activity/sse"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/testkit"
)

var alice = kernel.Principal{Owner: "alice"}

// open serves the stream for w into rec until ctx ends; done closes when
// the handler returns.
func open(ctx context.Context, w sse.Watcher, rec *recorder) (done chan struct{}) {
	mux := http.NewServeMux()
	sse.Register(mux, w)
	r := httptest.NewRequest("GET", "/activity/stream", nil).WithContext(identity.WithPrincipal(ctx, alice))
	done = make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, r)
	}()
	return done
}

// parse splits an event frame into its name and data.
func parse(t *testing.T, frame string) (string, map[string]any) {
	t.Helper()
	var name, data string
	for line := range strings.SplitSeq(strings.TrimSpace(frame), "\n") {
		if v, ok := strings.CutPrefix(line, "event: "); ok {
			name = v
		}
		if v, ok := strings.CutPrefix(line, "data: "); ok {
			data = v
		}
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(data), &m); err != nil {
		t.Fatalf("frame %q: %v", frame, err)
	}
	return name, m
}

// TestStreamSnapshotThenTrees (row 14): the first frame is the snapshot;
// a change to one of two trees is a trees frame of that tree alone, whole.
// Events carry no id.
func TestStreamSnapshotThenTrees(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newView("alice")
		v.put("t1", "a", "A")
		v.put("t2", "b", "B")
		rec := newRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		done := open(ctx, app.NewFollowFeed(v, v, realClock{}, app.DefaultCoalesce), rec)
		synctest.Wait()
		v.put("t2", "b", "B2")
		v.sigs <- app.Signal{Trees: []kernel.TreeID{"t2"}}
		time.Sleep(time.Second)
		synctest.Wait()
		ev := rec.events()
		if len(ev) != 3 || rec.code != http.StatusOK || rec.header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("code %d events %q", rec.code, ev)
		}
		name, snap := parse(t, ev[0])
		if trees := snap["trees"].(map[string]any); name != sse.EventSnapshot || len(trees) != 2 || strings.HasPrefix(ev[0], "id:") {
			t.Fatalf("first frame %q", ev[0])
		}
		if name, p := parse(t, ev[1]); name != sse.EventPref || p["topic"] != app.PrefTopicAll {
			t.Fatalf("second frame %q", ev[1])
		}
		name, d := parse(t, ev[2])
		trees := d["trees"].(map[string]any)
		t2, ok := trees["t2"].(map[string]any)
		if name != sse.EventTrees || len(trees) != 1 || !ok || t2["version"] != float64(2) || len(t2["branches"].([]any)) != 1 {
			t.Fatalf("trees frame %q", ev[2])
		}
		cancel()
		<-done
	})
}

// TestKeepaliveNeverReadsTheStore (row 13): an idle hour is 1800
// keepalives and no store read after the first snapshot.
func TestKeepaliveNeverReadsTheStore(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newView("alice")
		v.put("t1", "a", "A")
		rec := newRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		done := open(ctx, app.NewFollowFeed(v, v, realClock{}, app.DefaultCoalesce), rec)
		synctest.Wait()
		reads := v.readCount()
		time.Sleep(time.Hour)
		synctest.Wait()
		n := len(rec.snapshot()) - len(rec.events())
		if n != int(time.Hour/httpkit.Keepalive) || v.readCount() != reads {
			t.Fatalf("keepalives %d (want %d), reads %d -> %d", n, time.Hour/httpkit.Keepalive, reads, v.readCount())
		}
		cancel()
		<-done
	})
}

// A stalled client ends its stream even while the feed has nothing to
// send: the failed keepalive ends the handler, and its feed with it.
func TestStalledClientEndsIdleStream(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newView("alice")
		v.put("t1", "a", "A")
		rec := newRecorder()
		done := open(t.Context(), app.NewFollowFeed(v, v, realClock{}, app.DefaultCoalesce), rec)
		synctest.Wait()
		rec.stall()
		<-time.After(2 * httpkit.Keepalive)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("the stream outlived a failed keepalive")
		}
	})
}

// No subscription is 503; a feed that closes ends the response, so the
// client reconnects.
func TestStreamUnavailableAndClosed(t *testing.T) {
	rec := newRecorder()
	<-open(t.Context(), nil, rec)
	if rec.code != http.StatusServiceUnavailable {
		t.Fatalf("no watcher: %d", rec.code)
	}
	synctest.Test(t, func(t *testing.T) {
		rec := newRecorder()
		done := open(t.Context(), closing{}, rec)
		synctest.Wait()
		select {
		case <-done:
		default:
			t.Fatal("handler still running after the feed closed")
		}
	})
}

// A snapshot the server cannot encode ends the stream and is logged, not
// dropped as if the client had left.
func TestStreamLogsASnapshotItCannotWrite(t *testing.T) {
	logged := testkit.CaptureLogs(t)

	far := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) // JSON cannot write a year past 9999
	snap := domain.Snapshot{NextCursor: &domain.TreeCursor{LastActivityAt: far, Tree: "t1"}}
	rec := newRecorder()
	<-open(t.Context(), oneFrame{app.Frame{Snapshot: &snap}}, rec)
	if len(rec.events()) != 0 || !strings.Contains(logged.String(), "activity: snapshot frame") {
		t.Fatalf("events %q, log %q", rec.events(), logged.String())
	}
}

// oneFrame sends f and nothing after it.
type oneFrame struct{ f app.Frame }

func (o oneFrame) WatchWith(context.Context, kernel.Principal, app.WatchOptions) <-chan app.Frame {
	ch := make(chan app.Frame, 1)
	ch <- o.f
	return ch
}

type closing struct{}

func (closing) WatchWith(context.Context, kernel.Principal, app.WatchOptions) <-chan app.Frame {
	ch := make(chan app.Frame)
	close(ch)
	return ch
}

type blockingWatcher struct {
	entered chan struct{}
	release chan struct{}
}

func (b blockingWatcher) WatchWith(ctx context.Context, _ kernel.Principal, _ app.WatchOptions) <-chan app.Frame {
	close(b.entered)
	ch := make(chan app.Frame)
	go func() {
		defer close(ch)
		select {
		case <-b.release:
		case <-ctx.Done():
		}
	}()
	return ch
}

// Headers are flushed immediately after WriteHeader(200), before the watcher
// finishes its initial snapshot query.
func TestStreamFlushesHeadersBeforeSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		rec := newRecorder()
		w := blockingWatcher{entered: make(chan struct{}), release: make(chan struct{})}
		ctx, cancel := context.WithCancel(t.Context())
		done := open(ctx, w, rec)
		<-w.entered
		if rec.code != http.StatusOK || rec.header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("headers not written before Watch: code=%d ct=%q", rec.code, rec.header.Get("Content-Type"))
		}
		if rec.flushCount() < 1 {
			t.Fatalf("headers not flushed before Watch: flushes=%d", rec.flushCount())
		}
		if len(rec.snapshot()) != 0 {
			t.Fatalf("unexpected frames before snapshot: %q", rec.snapshot())
		}
		close(w.release)
		cancel()
		<-done
	})
}

func openPost(ctx context.Context, w sse.Watcher, body string, p *kernel.Principal, rec *recorder) (done chan struct{}) {
	mux := http.NewServeMux()
	sse.Register(mux, w)
	r := httptest.NewRequest("POST", "/activity/stream", strings.NewReader(body))
	if p != nil {
		r = r.WithContext(identity.WithPrincipal(ctx, *p))
	} else {
		r = r.WithContext(ctx)
	}
	done = make(chan struct{})
	go func() {
		defer close(done)
		mux.ServeHTTP(rec, r)
	}()
	return done
}

func TestPostStreamAnchoredWindowAndKnown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		base := time.Date(2026, 10, 30, 12, 0, 0, 0, time.UTC)
		v := newView("alice")
		v.putAt("t1", "b1", "One", base.Add(1*time.Second))
		v.putAt("t2", "b2", "Two", base.Add(2*time.Second))
		v.putAt("t3", "b3", "Three", base.Add(3*time.Second))

		rec := newRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		// t3 matches version 1 -> unchanged; t2 mismatches version 99 -> full; t1 is on page 2.
		body := `{"limit":2,"known":{"t3":1,"t2":99}}`
		done := openPost(ctx, app.NewFollowFeed(v, v, realClock{}, 0), body, &alice, rec)
		synctest.Wait()

		// Update t1 (outside top 2) and t3 (which was unchanged in snapshot):
		// both broadcast full branches in trees deltas.
		v.putAt("t1", "b1", "One updated", base.Add(4*time.Second))
		v.putAt("t3", "b3", "Three updated", base.Add(5*time.Second))
		v.sigs <- app.Signal{Trees: []kernel.TreeID{"t1", "t3"}}
		synctest.Wait()

		ev := rec.events()
		if len(ev) != 3 || rec.code != http.StatusOK || rec.header.Get("Content-Type") != "text/event-stream" {
			t.Fatalf("code %d events %q", rec.code, ev)
		}
		name, snap := parse(t, ev[0])
		if name != sse.EventSnapshot {
			t.Fatalf("first event %q, want snapshot", name)
		}
		if next, _ := snap["next_cursor"].(string); next == "" {
			t.Fatalf("snapshot missing next_cursor: %q", ev[0])
		}
		trees := snap["trees"].(map[string]any)
		if len(trees) != 2 {
			t.Fatalf("snapshot trees = %v, want 2", trees)
		}
		t3 := trees["t3"].(map[string]any)
		if t3["version"] != float64(1) || t3["unchanged"] != true {
			t.Fatalf("t3 = %v, want version=1 unchanged=true", t3)
		}
		if _, hasBranches := t3["branches"]; hasBranches {
			t.Fatalf("unchanged t3 must omit branches: %q", ev[0])
		}
		t2 := trees["t2"].(map[string]any)
		if t2["version"] != float64(1) || len(t2["branches"].([]any)) != 1 {
			t.Fatalf("t2 = %v, want full branches", t2)
		}
		if _, hasUnchanged := t2["unchanged"]; hasUnchanged {
			t.Fatalf("changed t2 must not set unchanged: %v", t2)
		}
		if name, p := parse(t, ev[1]); name != sse.EventPref || p["topic"] != app.PrefTopicAll {
			t.Fatalf("second event %q", ev[1])
		}
		name, delta := parse(t, ev[2])
		deltaTrees := delta["trees"].(map[string]any)
		dt3, _ := deltaTrees["t3"].(map[string]any)
		if name != sse.EventTrees || len(deltaTrees) != 2 || deltaTrees["t1"] == nil || dt3 == nil || dt3["unchanged"] != nil || len(dt3["branches"].([]any)) != 1 {
			t.Fatalf("third event = %q", ev[2])
		}

		cancel()
		<-done
	})
}

type captureWatcher struct {
	got app.WatchOptions
}

func (c *captureWatcher) WatchWith(_ context.Context, _ kernel.Principal, opts app.WatchOptions) <-chan app.Frame {
	c.got = opts
	ch := make(chan app.Frame)
	close(ch)
	return ch
}

func TestPostStreamValidationAndCaps(t *testing.T) {
	// Default limit when omitted is 50; limit > 200 is capped at 200.
	for _, tc := range []struct {
		name      string
		body      string
		wantLimit int
	}{
		{"empty object defaults to 50", `{}`, app.DefaultPageLimit},
		{"over cap clamped to 200", `{"limit":500}`, app.MaxPageLimit},
		{"explicit limit kept", `{"limit":30,"known":{"t1":2}}`, 30},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cw := &captureWatcher{}
			rec := newRecorder()
			<-openPost(t.Context(), cw, tc.body, &alice, rec)
			if rec.code != http.StatusOK || cw.got.Limit != tc.wantLimit {
				t.Fatalf("code=%d limit=%d, want 200 and %d", rec.code, cw.got.Limit, tc.wantLimit)
			}
		})
	}

	// Bad bodies return 400 without starting SSE.
	for _, bad := range []string{
		``,
		`{bad`,
		`{"unknown":1}`,
		`{"limit":10}{}`,
		`{"limit":0}`,
		`{"limit":-5}`,
		`{"limit":"50"}`,
		`{"known":{"t1":-1}}`,
	} {
		cw := &captureWatcher{}
		rec := newRecorder()
		<-openPost(t.Context(), cw, bad, &alice, rec)
		if rec.code != http.StatusBadRequest {
			t.Errorf("body %q: code=%d, want 400", bad, rec.code)
		}
	}

	// Unauthenticated -> 401; nil watcher -> 503.
	rec401 := newRecorder()
	<-openPost(t.Context(), &captureWatcher{}, `{}`, nil, rec401)
	if rec401.code != http.StatusUnauthorized {
		t.Fatalf("unauth POST = %d, want 401", rec401.code)
	}
	rec503 := newRecorder()
	<-openPost(t.Context(), nil, `{}`, &alice, rec503)
	if rec503.code != http.StatusServiceUnavailable {
		t.Fatalf("nil watcher POST = %d, want 503", rec503.code)
	}
}

func TestStreamPrefChangedPaths(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		v := newView("alice")
		v.put("t1", "a", "A")
		rec := newRecorder()
		ctx, cancel := context.WithCancel(t.Context())
		done := open(ctx, app.NewFollowFeed(v, v, realClock{}, app.DefaultCoalesce), rec)
		synctest.Wait()

		v.sigs <- app.Signal{
			Topics: map[string][]string{"space": {"docs", "notes/"}},
		}
		<-time.After(time.Second)
		synctest.Wait()

		v.sigs <- app.Signal{Topics: map[string][]string{"machines": nil}}
		<-time.After(time.Second)
		synctest.Wait()

		ev := rec.events()
		if len(ev) != 4 {
			t.Fatalf("got %d events, want 4: %q", len(ev), ev)
		}
		name1, p1 := parse(t, ev[2])
		if name1 != sse.EventPref || p1["topic"] != "space" {
			t.Fatalf("scoped frame = %q", ev[2])
		}
		paths, ok := p1["paths"].([]any)
		if !ok || len(paths) != 2 || paths[0] != "docs" || paths[1] != "notes/" {
			t.Fatalf("scoped paths = %#v, want [docs notes/]", p1["paths"])
		}
		name2, p2 := parse(t, ev[3])
		if name2 != sse.EventPref || p2["topic"] != "machines" {
			t.Fatalf("unscoped frame = %q", ev[3])
		}
		if _, hasPaths := p2["paths"]; hasPaths {
			t.Fatalf("unscoped frame unexpectedly included paths: %q", ev[3])
		}
		cancel()
		<-done
	})
}
