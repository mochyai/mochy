package app_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/identity"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/agui"
	"github.com/mochyai/mochy/internal/run/agui/aguitest"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loopapp "github.com/mochyai/mochy/internal/run/app/loop"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/run/sse"
	"github.com/mochyai/mochy/internal/runevent"
)

// A question the run's end settles reaches a profile 3 stream as one
// TOOL_CALL_RESULT, under the id of the metadata the end stores right
// after the result, with the card in mochy.display and no CUSTOM for the
// call; profile 2 still writes the result and the metadata apart.
func TestRunEndSettledQuestionStreamsAsOneResult(t *testing.T) {
	t.Parallel()
	one(t, func(t *testing.T, d fx) {
		w, in := claimed(t, d, "1", time.Minute)
		rs := adopted(t, d, &w, 2)
		rs[0].Effect, rs[0].Node = loopapp.EffectEnd, result(w, rs[0], "done", false)
		askQuestion(t, w, rs)
		if _, err := writes(d).RecordResults(ctx, w, rs); err != nil {
			t.Fatal(err)
		}
		if err := d.Stores.EndRun(ctx, endPlan(t, d, w.Ref.Run, in.Lease, rundomain.Failed(runevent.FailureInternal))); err != nil {
			t.Fatal(err)
		}
		mux := http.NewServeMux()
		sse.Register(mux, sse.Config{Queries: runapp.NewQueries(d.Runs), Exec: d.Stores.Exec,
			Log: slog.New(slog.NewTextHandler(io.Discard, nil))})
		read := func(profile string) []byte {
			t.Helper()
			req := httptest.NewRequest("GET", "/branches/"+string(w.Branch)+"/events?run="+string(w.Ref.Run)+profile, nil)
			req = req.WithContext(identity.WithPrincipal(req.Context(), kernel.Principal{Owner: owner}))
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusOK {
				t.Fatalf("stream = %d %s", rec.Code, rec.Body.String())
			}
			return rec.Body.Bytes()
		}
		call := rs[1].WireID
		var metaID string
		var p2 []string
		for f, err := range agui.ReadFrames(bytes.NewReader(read(""))) {
			if err != nil {
				t.Fatal(err)
			}
			var ev runevent.Event
			if err := json.Unmarshal(f.Data, &ev); err != nil {
				t.Fatal(err)
			}
			meta := ev.Type == runevent.Custom && ev.Name == runevent.ToolResultMetadataName
			if ev.ToolCallID == call || meta {
				p2 = append(p2, string(ev.Type)+" "+ev.Name)
			}
			if meta {
				metaID = f.ID
			}
		}
		if len(p2) != 2 || p2[0] != "TOOL_CALL_RESULT " || p2[1] != "CUSTOM tool_result_metadata" {
			t.Fatalf("profile 2 frames for the question %v, want the result then its metadata", p2)
		}

		body := read("&profile=3")
		events := aguitest.CheckStream(t, body)
		var ids []string
		for f, err := range agui.ReadFrames(bytes.NewReader(body)) {
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, f.ID)
		}
		var got []int
		for i, e := range events {
			switch e := e.(type) {
			case agui.ToolCallResult:
				if e.ToolCallID == call {
					got = append(got, i)
				}
			case agui.Custom:
				if e.Name == "mochy."+runevent.ToolResultMetadataName {
					t.Fatalf("profile 3 writes the metadata apart: %#v", e)
				}
			}
		}
		if len(got) != 1 || ids[got[0]] != metaID {
			t.Fatalf("results of the question at %v, ids %v; want one under the metadata's id %q", got, ids, metaID)
		}
		r := events[got[0]].(agui.ToolCallResult)
		card, _ := json.Marshal(r.Metadata["mochy.display"])
		if string(card) != `{"ask_user_question":{"status":"cancelled"}}` || r.Content.Parts != nil || r.Content.Text == "" {
			t.Fatalf("result %#v with display %s", r, card)
		}
	})
}
