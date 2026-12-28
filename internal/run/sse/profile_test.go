package sse_test

import (
	"net/http"
	"reflect"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/agui"
	"github.com/mochyai/mochy/internal/run/agui/aguitest"
	"github.com/mochyai/mochy/internal/run/sse"
	"github.com/mochyai/mochy/internal/runevent"
)

// read3 reads a stream in profile 3, checked against AG-UI 1.0.
func (f *fixture) read3(t *testing.T, path, lastID string) []agui.Event {
	t.Helper()
	rec := f.getProfile(t, path, "o1", lastID)
	if rec.Code != http.StatusOK {
		t.Fatalf("%s = %d %s", path, rec.Code, rec.Body.String())
	}
	return aguitest.CheckStream(t, rec.Body.Bytes())
}

func types(events []agui.Event) []agui.EventType {
	out := make([]agui.EventType, len(events))
	for i, e := range events {
		out[i] = e.EventType()
	}
	return out
}

func TestProfile3WritesAGUI10(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Planner")
	start := runevent.NewTextMessageStart("m1")
	start.ContentAt = 1000
	content := runevent.NewTextMessageContent("m1", "hello")
	content.ContentAt, content.PreviousContentAt = 1200, 900
	f.emit(t, se, start)
	f.emit(t, se, content)
	f.emit(t, se, runevent.NewTextMessageEnd("m1"))
	usage, err := runevent.NewCustom(runevent.MessageUsageName, runevent.MessageUsage{MessageID: "m1"})
	if err != nil {
		t.Fatal(err)
	}
	f.emit(t, se, usage)
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	events := f.read3(t, "/branches/b1/events?profile=3", "")
	started := events[0].(agui.RunStarted)
	want := agui.Metadata{
		"mochy.profile": float64(3), "mochy.sessionId": "b1", "mochy.execId": "r1", "mochy.agentId": "agent_1",
		"mochy.agentName": "Planner", "mochy.mode": "agent", "mochy.runKind": "user", "mochy.model": "claude-native",
		"mochy.startedAt": "2026-11-22T12:00:00Z", "mochy.resumeCursor": "0.0", "mochy.liveCursor": "1.6",
	}
	if started.ThreadID != "t1" || started.RunID != "admit-1" || started.ProtocolVersion != agui.Version ||
		!reflect.DeepEqual(numbersAsFloats(started.Metadata), want) {
		t.Errorf("RUN_STARTED = %+v", started)
	}
	if got := events[2].(agui.TextMessageContent); got.Timestamp != 1200 ||
		!reflect.DeepEqual(numbersAsFloats(got.Metadata), agui.Metadata{"mochy.previousContentAt": float64(900)}) {
		t.Errorf("content timing = %+v, want timestamp 1200 and mochy.previousContentAt 900", got)
	}
	if got := events[1].(agui.TextMessageStart); got.Timestamp != 1000 || got.Role != agui.RoleAssistant {
		t.Errorf("TEXT_MESSAGE_START = %+v", got)
	}
	if got := events[4].(agui.Custom); got.Name != "mochy.message_usage" {
		t.Errorf("CUSTOM name = %q, want the mochy. prefix", got.Name)
	}
	if fin := events[len(events)-1].(agui.RunFinished); fin.Outcome != nil {
		t.Errorf("completed run outcome = %#v, want none", fin.Outcome)
	}
}

func TestProfile3StopIsTheCancelledOutcome(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeChat, "builtin:chat", "Chat")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "partial"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Cancelled, Reason: "user_stop"})

	events := f.read3(t, "/branches/b1/events?profile=3", "")
	if n := len(events); events[n-2].EventType() != agui.EventTextMessageEnd {
		t.Fatalf("events = %v %#v, want the open message closed before the end", types(events), events)
	}
	if fin := events[len(events)-1].(agui.RunFinished); fin.Outcome != (agui.CancelledOutcome{}) || fin.RunID != "admit-1" {
		t.Errorf("terminal = %#v, want the cancelled outcome", fin)
	}
}

// A resumed stream opens what it continues: the message the cursor left
// open starts again before its remaining content.
func TestProfile3ResumeRestatesWhatIsOpen(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "first"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "second"))
	f.emit(t, se, runevent.NewTextMessageEnd("m1"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	full := parseSSE(t, f.getProfile(t, "/branches/b1/events?profile=3", "o1", "").Body)
	var firstID string
	for _, fr := range full {
		if fr.ev["delta"] == "first" {
			firstID = fr.id
		}
	}
	frames := parseSSE(t, f.getProfile(t, "/branches/b1/events?profile=3", "o1", firstID).Body)
	events := f.read3(t, "/branches/b1/events?profile=3", firstID)
	if events[1].EventType() != agui.EventTextMessageStart || events[2].(agui.TextMessageContent).Delta != "second" {
		t.Fatalf("events = %v, want the start restated before the rest", types(events))
	}
	if frames[1].id != "" {
		t.Errorf("restated start carries id %q; it must not move the cursor", frames[1].id)
	}
}

// The reply commits before its END is emitted. A takeover starting the
// next round must close the message without withdrawing the committed text.
func TestProfile3TakeoverAfterRoundCommit(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	if _, err := f.exec.OpenRound(se.lease, 1, ""); err != nil {
		t.Fatal(err)
	}
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "first"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "second"))
	f.cut(t, se)
	f.releaseLease(t, se)
	next := f.openAttempt(t, "r1", "r1", kernel.WriterKey("b1"), 2, "")
	f.endExec(t, next, execdomain.Outcome{Status: execdomain.Completed})

	const path = "/branches/b1/events?run=r1"
	var cursor string
	for _, want := range []string{"firstsecond", "second"} {
		var text string
		var closed, finished bool
		for _, fr := range f.stream3(t, path, cursor) {
			switch ev := fr.ev.(type) {
			case agui.TextMessageContent:
				if ev.Delta == "first" {
					cursor = fr.id
				}
				text += ev.Delta
			case agui.TextMessageEnd:
				closed = ev.MessageID == "m1"
			case agui.Custom:
				if ev.Name == "mochy."+sse.RoundDiscardName {
					t.Errorf("withdrew committed text at %s: %v", fr.id, ev.Value)
				}
			case agui.RunFinished:
				finished = true
			}
		}
		if cursor == "" || text != want || !closed || !finished {
			t.Fatalf("cursor %q, text %q (want %q), closed %v, finished %v", cursor, text, want, closed, finished)
		}
	}
}

// Withdrawing a round closes what it opened first.
func TestProfile3ClosesARoundBeforeWithdrawingIt(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "k", agentdomain.ModeAgent, "", "")
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "lost"))
	f.emit(t, se, runevent.RoundReset(1))
	f.emit(t, se, runevent.NewTextMessageStart("m2"))
	f.emit(t, se, runevent.NewTextMessageContent("m2", "kept"))
	f.emit(t, se, runevent.NewTextMessageEnd("m2"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	events := f.read3(t, "/branches/b1/events?profile=3", "")
	for i, e := range events {
		if c, ok := e.(agui.Custom); ok && c.Name == "mochy."+sse.RoundDiscardName {
			if end, ok := events[i-1].(agui.TextMessageEnd); !ok || end.MessageID != "m1" {
				t.Fatalf("before the discard: %#v, want m1 closed", events[i-1])
			}
			return
		}
	}
	t.Fatalf("no round discard in %v", types(events))
}

func TestUnknownProfileIsRefused(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	if rec := f.getProfile(t, "/branches/b1/events?profile=4", "o1", ""); rec.Code != http.StatusBadRequest {
		t.Fatalf("profile=4 = %d, want 400", rec.Code)
	}
}

// numbersAsFloats compares decoded numbers by value.
func numbersAsFloats(m agui.Metadata) agui.Metadata {
	out := agui.Metadata{}
	for k, v := range m {
		if n, ok := v.(interface{ Float64() (float64, error) }); ok {
			if f, err := n.Float64(); err == nil {
				v = f
			}
		}
		out[k] = v
	}
	return out
}
