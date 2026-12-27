package sse_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/agui"
	"github.com/mochyai/mochy/internal/run/agui/aguitest"
	"github.com/mochyai/mochy/internal/run/sse"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
)

// commit writes evs as the loop commits a result: staged in one Tx and
// written by that Tx's cut, so they show together once it commits.
func (f *fixture) commit(t *testing.T, se startedExec, evs ...runevent.Event) {
	t.Helper()
	err := f.db.InTx(context.Background(), func(ctx context.Context, tx store.Tx) error {
		u := f.exec.Unit(tx)
		for _, ev := range evs {
			b, err := json.Marshal(ev)
			if err != nil {
				return err
			}
			if _, err := f.exec.EmitHeldIn(u, se.lease, b); err != nil {
				return err
			}
		}
		return f.exec.CutRoundIn(ctx, u, se.attempt)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// image stores a PNG of owner whose bytes end in body and returns its
// stored blob key: different bodies are different images.
func (f *fixture) image(t *testing.T, owner kernel.OwnerID, body string) string {
	t.Helper()
	key, err := f.files.PutImage(context.Background(), owner, "image/png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\n"+body)))
	if err != nil {
		t.Fatal(err)
	}
	return key
}

// call opens and closes tool call id of message m1, as the model streams it.
func (f *fixture) call(t *testing.T, se startedExec, id string) {
	t.Helper()
	f.emit(t, se, runevent.NewToolCallStart(id, "Read", "m1"))
	f.emit(t, se, runevent.NewToolCallArgs(id, `{}`))
	f.emit(t, se, runevent.NewToolCallEnd(id))
}

// metadata is the tool_result_metadata of call: the display keys of d and
// the stored images.
func metadata(t *testing.T, call string, d map[string]any, images ...string) runevent.Event {
	t.Helper()
	v := map[string]any{"tool_call_id": call}
	for k, x := range d {
		v[k] = x
	}
	if len(images) > 0 {
		var list []map[string]string
		for _, k := range images {
			list = append(list, map[string]string{"mime_type": "image/png", "key": k})
		}
		v["images"] = list
	}
	ev, err := runevent.NewCustom(runevent.ToolResultMetadataName, v)
	if err != nil {
		t.Fatal(err)
	}
	return ev
}

type frame3 struct {
	id string
	ev agui.Event
}

// stream3 reads path in profile 3 from lastID, checked against AG-UI 1.0,
// with each event's id.
func (f *fixture) stream3(t *testing.T, path, lastID string) []frame3 {
	t.Helper()
	rec := f.getProfile(t, profile3Path(path), "o1", lastID)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
	}
	events := aguitest.CheckStream(t, rec.Body.Bytes())
	raw := parseSSE(t, bytes.NewReader(rec.Body.Bytes()))
	if len(raw) != len(events) {
		t.Fatalf("%d frames, %d events", len(raw), len(events))
	}
	out := make([]frame3, len(events))
	for i := range events {
		out[i] = frame3{raw[i].id, events[i]}
	}
	return out
}

// ids2 maps each TOOL_CALL_RESULT and tool_result_metadata of path in
// profile 2 to its frame id, keyed "result c1" and "metadata c1".
func (f *fixture) ids2(t *testing.T, path string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, fr := range parseSSE(t, f.getProfile(t, path, "o1", "").Body) {
		switch {
		case fr.typ() == "TOOL_CALL_RESULT":
			out["result "+fr.ev["toolCallId"].(string)] = fr.id
		case fr.name() == runevent.ToolResultMetadataName:
			v, _ := fr.ev["value"].(map[string]any)
			call, _ := v["tool_call_id"].(string)
			out["metadata "+call] = fr.id
		}
	}
	return out
}

// results are the TOOL_CALL_RESULT frames of fs by call.
func results(t *testing.T, fs []frame3) map[string][]frame3 {
	t.Helper()
	out := map[string][]frame3{}
	for _, fr := range fs {
		if r, ok := fr.ev.(agui.ToolCallResult); ok {
			out[r.ToolCallID] = append(out[r.ToolCallID], fr)
		}
	}
	return out
}

// metadataFrames counts the CUSTOM tool_result_metadata frames of fs.
func metadataFrames(fs []frame3) int {
	n := 0
	for _, fr := range fs {
		if c, ok := fr.ev.(agui.Custom); ok && c.Name == "mochy."+runevent.ToolResultMetadataName {
			n++
		}
	}
	return n
}

// display is the mochy.display of r, re-encoded for comparison.
// metaImages is r's mochy.images.
func metaImages(t *testing.T, r agui.ToolCallResult) []map[string]any {
	t.Helper()
	v, ok := r.Metadata["mochy.images"]
	if !ok {
		return nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func display(t *testing.T, r agui.ToolCallResult) string {
	t.Helper()
	d, ok := r.Metadata["mochy.display"]
	if !ok {
		return ""
	}
	b, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// parts are r's text parts and the URL sources of its image parts.
func parts(t *testing.T, r agui.ToolCallResult) (text []string, urls []string) {
	t.Helper()
	for _, p := range r.Content.Parts {
		switch p := p.(type) {
		case agui.TextPart:
			text = append(text, p.Text)
		case agui.ImagePart:
			s, ok := p.Source.(agui.URLSource)
			if !ok || s.MimeType != "image/png" {
				t.Fatalf("image source %#v, want a url with its mime type", p.Source)
			}
			urls = append(urls, s.Value)
		default:
			t.Fatalf("part %#v", p)
		}
	}
	return text, urls
}

// A result and the metadata stored right after it are one TOOL_CALL_RESULT
// in profile 3, under the metadata's id: its images are signed image parts
// after its text, the rest of the display is mochy.display without the
// call's id or the images, and no CUSTOM follows. Profile 2 still writes
// both, the images signed in the CUSTOM.
func TestProfile3MergesAResultWithItsMetadata(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.call(t, se, "c1")
	web := map[string]any{"web_fetch": map[string]string{"title": "Chart", "host": "e.x"}}
	f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "Read image: chart.png"), metadata(t, "c1", web, f.image(t, "o1", "img")))
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	fs := f.stream3(t, "/branches/b1/events", "")
	got := results(t, fs)["c1"]
	if len(got) != 1 || metadataFrames(fs) != 0 {
		t.Fatalf("%d results and %d metadata frames for c1, want one merged frame", len(got), metadataFrames(fs))
	}
	if ids := f.ids2(t, "/branches/b1/events"); got[0].id != ids["metadata c1"] || got[0].id == ids["result c1"] {
		t.Fatalf("merged frame id %q, want the metadata's %q", got[0].id, ids["metadata c1"])
	}
	r := got[0].ev.(agui.ToolCallResult)
	text, urls := parts(t, r)
	if len(text) != 1 || text[0] != "Read image: chart.png" || len(urls) != 1 || !strings.HasPrefix(urls[0], "/api/blob/") {
		t.Fatalf("content %#v, want the text then the signed image", r.Content)
	}
	if d := display(t, r); d != `{"web_fetch":{"host":"e.x","title":"Chart"}}` {
		t.Fatalf("display %s", d)
	}
	if r.MessageID != "n1" || r.Role != agui.RoleTool || r.Timestamp != 0 {
		t.Fatalf("result %#v", r)
	}

	var signed bool
	for _, fr := range parseSSE(t, f.getProfile(t, "/branches/b1/events", "o1", "").Body) {
		if fr.name() == runevent.ToolResultMetadataName {
			v, _ := fr.ev["value"].(map[string]any)
			imgs, _ := v["images"].([]any)
			u, _ := imgs[0].(map[string]any)["url"].(string)
			signed = strings.HasPrefix(u, "/api/blob/")
		}
	}
	if !signed {
		t.Fatal("profile 2 does not write the signed metadata")
	}
}

// What the metadata holds decides the frame: display alone keeps the text
// content and adds mochy.display; images alone make URL-only parts and
// list the images, with their identities, under mochy.images alone;
// metadata with only the call's id is a plain result frame, still under
// the metadata's id.
func TestProfile3MergedResultShapes(t *testing.T) {
	t.Parallel()
	bg := map[string]any{"background_task": map[string]string{"task_id": "ex_7", "status": "running"}}
	for _, c := range []struct {
		name    string
		display map[string]any
		images  bool
		parts   bool
		want    string
	}{
		{"display only", bg, false, false, `{"background_task":{"status":"running","task_id":"ex_7"}}`},
		{"images only", nil, true, true, ""},
		{"the call's id only", nil, false, false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
			f.call(t, se, "c1")
			var images []string
			if c.images {
				images = append(images, f.image(t, "o1", "a"), f.image(t, "o1", "b"))
			}
			f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "receipt"), metadata(t, "c1", c.display, images...))
			f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

			fs := f.stream3(t, "/branches/b1/events", "")
			got := results(t, fs)["c1"]
			if len(got) != 1 || metadataFrames(fs) != 0 || got[0].id != f.ids2(t, "/branches/b1/events")["metadata c1"] {
				t.Fatalf("results %+v, %d metadata frames; want one frame under the metadata's id", got, metadataFrames(fs))
			}
			r := got[0].ev.(agui.ToolCallResult)
			if d := display(t, r); d != c.want {
				t.Fatalf("metadata %v, want display %q", r.Metadata, c.want)
			}
			if want := len(images); len(metaImages(t, r)) != want || c.want == "" && want == 0 && r.Metadata != nil {
				t.Fatalf("metadata %v, want %d images", r.Metadata, want)
			}
			if !c.parts {
				if r.Content.Parts != nil || r.Content.Text != "receipt" {
					t.Fatalf("content %#v, want the text", r.Content)
				}
				return
			}
			var want []string
			for _, key := range images {
				s, err := f.files.Sign(context.Background(), "o1", key)
				if err != nil {
					t.Fatal(err)
				}
				want = append(want, s.URL)
			}
			if text, urls := parts(t, r); len(text) != 1 || !slices.Equal(urls, want) || urls[0] == urls[1] {
				t.Fatalf("content %#v, want the text, then images %v in their order", r.Content, want)
			}
			for i, img := range metaImages(t, r) {
				if img["url"] != want[i] || img["s3_key"] != images[i] || img["origin_key"] != "key:"+images[i] || img["key"] != nil {
					t.Fatalf("mochy.images[%d] = %v, want %s under %s", i, img, images[i], want[i])
				}
			}
		})
	}
}

// An image the owner may not sign is left out of the parts and logged;
// the display stays. When no image signs, the content is the text.
func TestProfile3LeavesOutImagesThatDoNotSign(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		owned bool
		urls  int
	}{{"one of two", true, 1}, {"all", false, 0}} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			var logs bytes.Buffer
			mux := http.NewServeMux()
			sse.Register(mux, sse.Config{Queries: f.queries, Exec: f.exec, Files: f.files, Models: f.catalog, Clock: f.clk,
				Log: slog.New(slog.NewTextHandler(&logs, nil))})
			f.handler = mux
			se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
			f.call(t, se, "c1")
			images := []string{f.image(t, "o2", "img")}
			if c.owned {
				images = append(images, f.image(t, "o1", "img"))
			}
			web := map[string]any{"web_fetch": map[string]string{"host": "e.x"}}
			f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "two images"), metadata(t, "c1", web, images...))
			f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

			got := results(t, f.stream3(t, "/branches/b1/events", ""))["c1"]
			if len(got) != 1 {
				t.Fatalf("results %+v", got)
			}
			r := got[0].ev.(agui.ToolCallResult)
			if c.urls == 0 && (r.Content.Parts != nil || r.Content.Text != "two images") {
				t.Fatalf("content %#v, want the text alone", r.Content)
			}
			if _, urls := parts(t, r); len(urls) != c.urls {
				t.Fatalf("%d image parts, want %d", len(urls), c.urls)
			}
			if display(t, r) != `{"web_fetch":{"host":"e.x"}}` {
				t.Fatalf("display %v", r.Metadata)
			}
			listed := metaImages(t, r)
			if len(listed) != len(images) || listed[0]["s3_key"] != images[0] || listed[0]["url"] != nil {
				t.Fatalf("mochy.images %v, want every image in order, the unsigned one without a url", listed)
			}
			if !strings.Contains(logs.String(), "blob not signed") {
				t.Fatalf("the refused signing is not logged: %q", logs.String())
			}
		})
	}
}

// A result with nothing after it yet is written at once: the stream does
// not hold it back for metadata that may never come. The request names
// its run, so no replay_end comes after the result to let it out.
func TestProfile3DoesNotWaitAfterAResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.call(t, se, "c1")
	f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "ok"))
	nw := newNotifyWriter()
	done := make(chan struct{})
	go func() {
		defer close(done)
		req := httptest.NewRequest("GET", "/branches/b1/events?run=r1&profile=3", nil).WithContext(
			identity.WithPrincipal(context.Background(), kernel.Principal{Owner: "o1"}))
		f.handler.ServeHTTP(nw, req)
	}()
	nw.waitFor(t, `"type":"TOOL_CALL_RESULT"`)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
	<-done
	aguitest.CheckStream(t, []byte(nw.body()))
}

// A result that ends one read batch merges with the metadata that opens
// the next.
func TestProfile3MergesAcrossReadBatches(t *testing.T) {
	t.Parallel()
	f := newFixtureReading(t, 2)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewToolCallStart("c1", "Read", "m1"))
	f.emit(t, se, runevent.NewToolCallEnd("c1"))
	// GenStart 1, start 2, end 3: the result is 4, the last of the second
	// batch, and its metadata 5 opens the third.
	f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "ok"), metadata(t, "c1", nil, f.image(t, "o1", "img")))
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	fs := f.stream3(t, "/branches/b1/events", "")
	got := results(t, fs)["c1"]
	if len(got) != 1 || metadataFrames(fs) != 0 || got[0].id != "1.5" {
		t.Fatalf("results %+v, %d metadata frames; want one frame under 1.5", got, metadataFrames(fs))
	}
}

// An older log holds two results before their metadata. Neither result has
// its metadata next to it: each goes out under its own id, and the
// metadata as CUSTOM frames after them.
func TestProfile3KeepsAnOlderLogsOrder(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.call(t, se, "c1")
	f.call(t, se, "c2")
	img := f.image(t, "o1", "img")
	f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "one"), runevent.NewToolCallResult("n2", "c2", "two"),
		metadata(t, "c1", nil, img), metadata(t, "c2", nil, img))
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	ids := f.ids2(t, "/branches/b1/events")
	var got []string
	for _, fr := range f.stream3(t, "/branches/b1/events", "") {
		switch e := fr.ev.(type) {
		case agui.ToolCallResult:
			if fr.id != ids["result "+e.ToolCallID] || e.Content.Parts != nil || e.Metadata != nil {
				t.Fatalf("result %s = %q %#v, want it alone under its own id", e.ToolCallID, fr.id, e)
			}
			got = append(got, "result "+e.ToolCallID)
		case agui.Custom:
			if e.Name == "mochy."+runevent.ToolResultMetadataName {
				got = append(got, "metadata")
			}
		}
	}
	if want := "result c1,result c2,metadata,metadata"; strings.Join(got, ",") != want {
		t.Fatalf("frames %v, want %s", got, want)
	}
}

// Resuming never shows a result twice: from the merged frame nothing of
// the call comes again; from a result an older stream sent alone, only its
// metadata; from before the result, the merged frame; from the round in
// progress, the merged frame.
func TestProfile3ResumesAroundAMergedResult(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.call(t, se, "c1")
	f.cut(t, se)
	f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "ok"), metadata(t, "c1", nil, f.image(t, "o1", "img")))
	if _, err := f.exec.OpenRound(se.lease, 2, "m1"); err != nil {
		t.Fatal(err)
	}
	f.emit(t, se, runevent.NewTextMessageStart("m2"))
	f.emit(t, se, runevent.NewTextMessageContent("m2", "done"))
	f.emit(t, se, runevent.NewTextMessageEnd("m2"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	ids := f.ids2(t, "/branches/b1/events")
	var end string
	for _, fr := range f.stream3(t, "/branches/b1/events", "") {
		if e, ok := fr.ev.(agui.ToolCallEnd); ok && e.ToolCallID == "c1" {
			end = fr.id
		}
	}
	for _, c := range []struct {
		name, path, cursor string
		merged, custom     int
	}{
		{"from the merged frame", "/branches/b1/events", ids["metadata c1"], 0, 0},
		{"from the result alone", "/branches/b1/events", ids["result c1"], 0, 1},
		{"from before the result", "/branches/b1/events", end, 1, 0},
		{"from the round in progress", "/branches/b1/events?from=round", "", 1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			fs := f.stream3(t, c.path, c.cursor)
			merged := 0
			for _, fr := range results(t, fs)["c1"] {
				if _, urls := parts(t, fr.ev.(agui.ToolCallResult)); len(urls) == 1 && fr.id == ids["metadata c1"] {
					merged++
				}
			}
			if len(results(t, fs)["c1"]) != c.merged || merged != c.merged || metadataFrames(fs) != c.custom {
				t.Fatalf("results %+v and %d metadata frames, want %d merged and %d metadata",
					results(t, fs)["c1"], metadataFrames(fs), c.merged, c.custom)
			}
		})
	}
}

// A result that waited for a successor which is not its metadata goes out
// first, under its own id: before a stop's seal, before a chunk that does
// not decode (then the error), before a new gen's restart.
func TestProfile3LetsAWaitingResultOut(t *testing.T) {
	t.Parallel()
	t.Run("before a stop", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
		f.call(t, se, "c1")
		f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "closed"))
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Cancelled, Reason: "user_stop"})
		fs := f.stream3(t, "/branches/b1/events?run=r1", "")
		n := len(fs)
		r, ok := fs[n-2].ev.(agui.ToolCallResult)
		if !ok || fs[n-2].id != f.ids2(t, "/branches/b1/events")["result c1"] || r.ToolCallID != "c1" {
			t.Fatalf("before the end: %q %#v, want the result under its own id", fs[n-2].id, fs[n-2].ev)
		}
		if fin := fs[n-1].ev.(agui.RunFinished); fin.Outcome != (agui.CancelledOutcome{}) {
			t.Fatalf("end %#v", fin)
		}
	})
	t.Run("before a chunk that does not decode", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
		f.call(t, se, "c1")
		f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "ok"))
		if _, err := f.exec.EmitEvent(se.lease, []byte(`{"type":`)); err != nil {
			t.Fatal(err)
		}
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
		fs := f.stream3(t, "/branches/b1/events?run=r1", "")
		n := len(fs)
		if _, ok := fs[n-2].ev.(agui.ToolCallResult); !ok || fs[n-2].id == "" {
			t.Fatalf("before the error: %#v, want the result with its id", fs[n-2].ev)
		}
		if _, ok := fs[n-1].ev.(agui.RunError); !ok {
			t.Fatalf("end %#v, want RUN_ERROR", fs[n-1].ev)
		}
	})
	t.Run("before a new gen", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
		f.emit(t, se, runevent.NewTextMessageStart("m1"))
		f.emit(t, se, runevent.NewTextMessageContent("m1", "half"))
		f.call(t, se, "c1")
		f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "ok"))
		f.releaseLease(t, se)
		se2 := f.openAttempt(t, "r1", "r1", kernel.WriterKey("b1"), 1, "")
		f.endExec(t, se2, execdomain.Outcome{Status: execdomain.Completed})
		var got []string
		for _, fr := range f.stream3(t, "/branches/b1/events?run=r1", "") {
			switch e := fr.ev.(type) {
			case agui.ToolCallResult:
				got = append(got, "result "+fr.id)
			case agui.Custom:
				got = append(got, e.Name)
			}
		}
		want := "result " + f.ids2(t, "/branches/b1/events")["result c1"] + ",mochy." + sse.RoundDiscardName
		if strings.Join(got, ",") != want {
			t.Fatalf("frames %v, want %s", got, want)
		}
	})
}

func TestProfile3ForwardsTodoDisplay(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.call(t, se, "c1")
	todoMeta, err := runevent.NewCustom(runevent.ToolResultMetadataName, runevent.ToolResultMetadata{
		ToolCallID: "c1",
		Todo:       json.RawMessage(`{"action":"init","todos":[{"content":"Inspect handler","status":"in_progress"}],"active":{"step":1,"content":"Inspect handler"},"started":{"step":1,"content":"Inspect handler"}}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.commit(t, se, runevent.NewToolCallResult("n1", "c1", "Plan shown (1 step; active: #1 Inspect handler)."), todoMeta)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	fs := f.stream3(t, "/branches/b1/events", "")
	got := results(t, fs)["c1"]
	if len(got) != 1 || metadataFrames(fs) != 0 {
		t.Fatalf("%d results and %d metadata frames for c1, want one merged frame", len(got), metadataFrames(fs))
	}
	r := got[0].ev.(agui.ToolCallResult)
	wantDisplay := `{"todo":{"action":"init","active":{"content":"Inspect handler","step":1},"started":{"content":"Inspect handler","step":1},"todos":[{"content":"Inspect handler","status":"in_progress"}]}}`
	if d := display(t, r); d != wantDisplay {
		t.Fatalf("mochy.display = %s, want %s", d, wantDisplay)
	}
}
