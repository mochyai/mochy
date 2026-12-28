package sse_test

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/runevent"
)

var updateStreams = flag.Bool("update-streams", false, "rewrite the web client's profile streams")

// streamsFile is where the web client's tests read the streams: what
// profile 2 and profile 3 write for the same stored events.
var streamsFile = filepath.Join("..", "..", "..", "web", "src", "shared", "api", "sse", "testdata", "profile-streams.json")

type profileStream struct {
	Name string           `json:"name"`
	P2   []map[string]any `json:"p2"`
	P3   []map[string]any `json:"p3"`
}

// The web client reads profile 2 through its own upcast and must build
// the same conversation from either profile; the streams pin both to what
// the server writes. In "stop" the profiles write frame for frame; in the
// others profile 3 also opens and closes what a connection continues and
// withdraws, and in "tool results" it writes a result and the metadata
// stored right after it as one TOOL_CALL_RESULT.
func TestProfileStreamsForTheWebClient(t *testing.T) {
	t.Parallel()
	var streams []profileStream
	read := func(f *fixture, name, path, lastID string) {
		t.Helper()
		frames := func(p string) []map[string]any {
			var out []map[string]any
			for _, fr := range parseSSE(t, f.getProfile(t, p, "o1", lastID).Body) {
				out = append(out, fr.ev)
			}
			return out
		}
		streams = append(streams, profileStream{name, frames(path), frames(profile3Path(path))})
	}
	at := func(ev runevent.Event, content, previous int64) runevent.Event {
		ev.ContentAt, ev.PreviousContentAt = content, previous
		return ev
	}
	custom := func(name string, v any) runevent.Event {
		ev, err := runevent.NewCustom(name, v)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}

	stop := newFixture(t)
	se := stop.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Planner")
	activity, err := runevent.NewActivitySnapshot("a1", "context_compaction", map[string]any{"message_id": 4})
	if err != nil {
		t.Fatal(err)
	}
	for _, ev := range []runevent.Event{
		runevent.NewStepStarted("context_compaction"),
		activity,
		runevent.NewStepFinished("context_compaction"),
		at(runevent.NewReasoningStart("m1"), 1000, 900),
		runevent.NewReasoningMessageStart("m1r"),
		at(runevent.NewReasoningMessageContent("m1r", "think"), 1100, 0),
		runevent.NewReasoningMessageEnd("m1r"),
		runevent.NewReasoningEnd("m1"),
		custom(runevent.ReasoningDurationName, runevent.ReasoningDuration{MessageID: "m1", DurationMS: 100}),
		at(runevent.NewToolCallStart("c1", "Read", "m1"), 1200, 1100),
		runevent.NewToolCallArgs("c1", `{"path":"a"}`),
		runevent.NewToolCallEnd("c1"),
		runevent.NewToolCallResult("m2", "c1", "ok"),
		custom(runevent.MessageUsageName, runevent.MessageUsage{MessageID: "m1", Usage: runevent.Usage{Input: 3, Total: 3}}),
		at(runevent.NewTextMessageStart("m3"), 1300, 1200),
		at(runevent.NewTextMessageContent("m3", "partial"), 1300, 0),
		at(custom("image_content", map[string]any{"messageId": "m3", "url": "data:image/png;base64,AAAA"}), 1350, 0),
	} {
		stop.emit(t, se, ev)
	}
	stop.cut(t, se)
	stop.endExec(t, se, execdomain.Outcome{Status: execdomain.Cancelled, Reason: "user_stop"})
	read(stop, "stop", "/branches/b1/events?run=r1", "")
	if s := streams[0]; len(s.P2) != len(s.P3) {
		t.Fatalf("stop: profile 2 writes %d frames, profile 3 %d", len(s.P2), len(s.P3))
	}

	withdrawn := newFixture(t)
	se = withdrawn.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "", "")
	for _, ev := range []runevent.Event{
		at(runevent.NewReasoningStart("m1"), 1000, 0),
		runevent.NewReasoningMessageStart("m1r"),
		runevent.NewReasoningMessageContent("m1r", "lost thought"),
		at(runevent.NewToolCallStart("c1", "Read", "m1"), 1100, 1000),
		runevent.NewToolCallArgs("c1", `{"pa`),
		runevent.RoundReset(1),
		at(runevent.NewTextMessageStart("m2"), 2000, 0),
		at(runevent.NewTextMessageContent("m2", "kept"), 2000, 0),
		runevent.NewTextMessageEnd("m2"),
	} {
		withdrawn.emit(t, se, ev)
	}
	withdrawn.cut(t, se)
	withdrawn.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
	read(withdrawn, "withdrawn round", "/branches/b1/events?run=r1", "")

	resumed := newFixture(t)
	se = resumed.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "", "")
	for _, ev := range []runevent.Event{
		at(runevent.NewTextMessageStart("m1"), 1000, 0),
		at(runevent.NewTextMessageContent("m1", "first"), 1000, 0),
		at(runevent.NewToolCallStart("c1", "Read", "m1"), 1100, 1000),
		runevent.NewToolCallArgs("c1", `{"pa`),
		runevent.NewToolCallArgs("c1", `th":"a"}`),
		runevent.NewToolCallEnd("c1"),
		runevent.NewToolCallResult("m2", "c1", "ok"),
		at(runevent.NewTextMessageContent("m1", " second"), 1200, 1100),
		runevent.NewTextMessageEnd("m1"),
	} {
		resumed.emit(t, se, ev)
	}
	resumed.cut(t, se)
	resumed.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
	streams = append(streams, reconnect(t, resumed))

	results := newFixture(t)
	se = results.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "", "")
	for _, ev := range toolResultEvents(t, custom) {
		results.emit(t, se, ev)
	}
	results.cut(t, se)
	results.endExec(t, se, execdomain.Outcome{Status: execdomain.Cancelled, Reason: "user_stop"})
	read(results, "tool results", "/branches/b1/events?run=r1", "")

	flat := newFixture(t)
	se = flat.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "", "")
	for _, ev := range []runevent.Event{
		runevent.NewTextMessageStart("m1"),
		runevent.NewTextMessageContent("m1", "running"),
		runevent.NewTextMessageEnd("m1"),
		runevent.NewToolCallStart("c1", "Bash", "m1"),
		runevent.NewToolCallArgs("c1", `{}`),
		runevent.NewToolCallEnd("c1"),
		runevent.NewToolCallResult("r1", "c1", "Started in the background"),
		custom(runevent.ToolResultMetadataName, runevent.ToolResultMetadata{
			ToolCallID:     "c1",
			Command:        json.RawMessage(`{"session_id":"s1","header_lines":1}`),
			BackgroundTask: json.RawMessage(`{"task_id":"ex_9","status":"running"}`),
			SandboxLocked:  true,
		}),
	} {
		flat.emit(t, se, ev)
	}
	flat.cut(t, se)
	flat.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
	read(flat, "flat tool display", "/branches/b1/events?run=r1", "")

	got, err := json.MarshalIndent(streams, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	got = append(got, '\n')
	if *updateStreams {
		if err := os.WriteFile(streamsFile, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(streamsFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is out of date; rerun with -update-streams and run the web tests\ngot:\n%s", streamsFile, got)
	}
}

// toolResultEvents are the results of one run's calls as the server
// stores them: an image with display data, display data alone, neither, a
// stop closing two questions (each status, result and metadata in turn),
// and two results of an older log whose metadata comes after both. The
// image URL is one signing leaves as it is: a signed URL changes with every
// signing key. A stored image is shown by its identity: one of another
// owner, which never signs, a scaled copy that names its original.
func toolResultEvents(t *testing.T, custom func(string, any) runevent.Event) []runevent.Event {
	t.Helper()
	image := []map[string]string{{"mime_type": "image/png", "url": "/api/blob/u%2Fo1%2Fimages%2Fchart?sig=fixed"}}
	stored := []any{image[0], runevent.ShownImage{MIMEType: "image/jpeg", Key: "u/o2/images/copy.jpg",
		Attach: resourceuri.AttachmentRef{Node: "r6", Index: 0}, Source: resourceuri.AttachmentRef{Node: "m0", Index: 1},
		OriginBlobKey: "u/o2/images/original.png"}}
	question := func(call, status string) runevent.Event {
		return custom(runevent.AskUserQuestionName, runevent.AskUserQuestion{QuestionID: "q_" + call, ToolCallID: call, Status: status})
	}
	card := func(call string) runevent.Event {
		return custom(runevent.ToolResultMetadataName, runevent.ToolResultMetadata{ToolCallID: call,
			AskUserQuestion: json.RawMessage(`{"status":"cancelled"}`)})
	}
	evs := []runevent.Event{runevent.NewTextMessageStart("m1"), runevent.NewTextMessageContent("m1", "looking"),
		runevent.NewTextMessageEnd("m1")}
	for _, c := range [][2]string{{"c1", "WebFetch"}, {"c2", "Bash"}, {"c3", "Read"}, {"c6", "Read"}, {"c7", "Read"},
		{"c4", "AskUserQuestion"}, {"c5", "AskUserQuestion"}} {
		evs = append(evs, runevent.NewToolCallStart(c[0], c[1], "m1"), runevent.NewToolCallArgs(c[0], `{}`), runevent.NewToolCallEnd(c[0]))
	}
	return append(evs,
		runevent.NewToolCallResult("r1", "c1", "# Chart"),
		custom(runevent.ToolResultMetadataName, map[string]any{"tool_call_id": "c1",
			"web_fetch": map[string]string{"title": "Chart", "host": "e.x"}, "images": image}),
		runevent.NewToolCallResult("r2", "c2", "Started in the background"),
		custom(runevent.ToolResultMetadataName, runevent.ToolResultMetadata{ToolCallID: "c2",
			BackgroundTask: json.RawMessage(`{"task_id":"ex_7","status":"running"}`)}),
		runevent.NewToolCallResult("r3", "c3", "ok"),
		runevent.NewToolCallResult("r6", "c6", "Read image: a.png"),
		runevent.NewToolCallResult("r7", "c7", "Read image: b.png"),
		custom(runevent.ToolResultMetadataName, map[string]any{"tool_call_id": "c6", "images": stored}),
		custom(runevent.ToolResultMetadataName, map[string]any{"tool_call_id": "c7", "images": image}),
		question("c4", runevent.QuestionPending), question("c5", runevent.QuestionPending),
		question("c4", runevent.QuestionCancelled), runevent.NewToolCallResult("r4", "c4", "The user stopped the run"), card("c4"),
		question("c5", runevent.QuestionCancelled), runevent.NewToolCallResult("r5", "c5", "The user stopped the run"), card("c5"),
	)
}

// reconnect is what one client follows across a reconnect in the middle
// of a tool call: the first connection up to the cursor, then the resumed
// one without the RUN_STARTED and replay_end the client keeps to itself.
func reconnect(t *testing.T, f *fixture) profileStream {
	t.Helper()
	follow := func(profile string) []map[string]any {
		first := parseSSE(t, f.getProfile(t, "/branches/b1/events?run=r1"+profile, "o1", "").Body)
		var out []map[string]any
		cursor := ""
		for _, fr := range first {
			out = append(out, fr.ev)
			if fr.typ() == "TOOL_CALL_ARGS" {
				cursor = fr.id
				break
			}
		}
		for _, fr := range parseSSE(t, f.getProfile(t, "/branches/b1/events?run=r1"+profile, "o1", cursor).Body) {
			if fr.typ() == "RUN_STARTED" || fr.name() == "replay_end" || fr.name() == "mochy.replay_end" {
				continue
			}
			out = append(out, fr.ev)
		}
		return out
	}
	return profileStream{"reconnected mid-call", follow(""), follow("&profile=3")}
}
