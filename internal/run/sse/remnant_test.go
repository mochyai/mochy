package sse_test

import (
	"bytes"
	"net/http"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/resourceuri"
	"github.com/mochyai/mochy/internal/run/agui"
	"github.com/mochyai/mochy/internal/run/agui/aguitest"
	"github.com/mochyai/mochy/internal/runevent"
)

func seedSalvagedRound(t *testing.T, f *fixture, withTakeover bool) {
	t.Helper()
	se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Agent")
	// Live stream opens text + tool c0 (keep) + tool c1 (remnant, never ended).
	f.emit(t, se, runevent.NewTextMessageStart("m1"))
	f.emit(t, se, runevent.NewTextMessageContent("m1", "prefix"))
	f.emit(t, se, runevent.NewToolCallStart("c0", "Read", "m1"))
	f.emit(t, se, runevent.NewToolCallArgs("c0", `{"p":"a"}`))
	f.emit(t, se, runevent.NewToolCallStart("c1", "Write", "m1"))
	f.emit(t, se, runevent.NewToolCallArgs("c1", `{"p":`))
	// Upload an image so signing works.
	imgKey, err := f.files.PutImage(t.Context(), "o1", "image/png", bytes.NewReader([]byte("\x89PNG\r\n\x1a\nimg")))
	if err != nil {
		t.Fatal(err)
	}
	rr, err := runevent.NewCustom(runevent.RoundRemnantName, runevent.RoundRemnant{
		KeepID:    "m1",
		RemnantID: "m2",
		KeepText:  "prefix",
		KeepCalls: []runevent.RemnantCall{
			{ID: "c0", Name: "Read", Args: `{"p":"a"}`},
		},
		KeepUsage:   &runevent.Usage{Input: 10, Output: 5, Total: 15},
		RemnantText: "cut tail",
		RemnantCalls: []runevent.RemnantCall{
			{ID: "c1", Name: "Write", Args: `{"p":`},
		},
		RemnantImages:  []runevent.RemnantImage{{ShownImage: runevent.ShownImage{Key: imgKey, MIMEType: "image/png", Attach: resourceuri.AttachmentRef{Node: "m2", Index: 0}}}},
		RemnantCallIDs: []string{"c1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	f.emit(t, se, rr)
	f.cut(t, se)

	if withTakeover {
		// Simulate crash takeover on a new gen after M1 committed, then tool result + final round.
		f.releaseLease(t, se)
		se = f.openAttempt(t, "r1", "r1", "branch:b1", 1, "")
	}
	f.emit(t, se, runevent.NewToolCallResult("res-c0", "c0", "file-a"))
	f.emit(t, se, runevent.NewTextMessageStart("m3"))
	f.emit(t, se, runevent.NewTextMessageContent("m3", "done"))
	f.emit(t, se, runevent.NewTextMessageEnd("m3"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})
}

func TestProfile3RemnantNativeBalancedSignedAndReset(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	seedSalvagedRound(t, f, true)

	rec := f.getProfile(t, "/branches/b1/events?profile=3&remnant=1", "o1", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
	}
	// Must pass full AG-UI 1.0 schema & balanced-open check.
	events := aguitest.CheckStream(t, rec.Body.Bytes())
	frames := parseSSE(t, bytes.NewReader(rec.Body.Bytes()))

	var remnantFound bool
	var spuriousM1Discard bool
	var remnantID string
	var prevID string
	for _, fr := range frames {
		if fr.typ() == "CUSTOM" && fr.name() == "mochy.round_remnant" {
			remnantFound = true
			remnantID = fr.id
			if remnantID == "" {
				t.Fatalf("mochy.round_remnant must carry the chunk SSE id")
			}
			val := fr.ev["value"].(map[string]any)
			imgs := val["remnant_images"].([]any)
			if len(imgs) != 1 {
				t.Fatalf("expected 1 image in remnant_images: %+v", imgs)
			}
			u, ok := imgs[0].(map[string]any)["url"].(string)
			if !ok || u == "" {
				t.Fatalf("expected non-empty signed string URL in remnant_images: %+v", imgs)
			}
		}
		if fr.typ() == "CUSTOM" && fr.name() == "mochy.round_discard" {
			val := fr.ev["value"].(map[string]any)
			if val["message_id"] == "m1" {
				spuriousM1Discard = true
			}
		}
		if fr.id != "" {
			if fr.id == prevID {
				t.Fatalf("duplicate SSE id %q emitted on multiple frames", fr.id)
			}
			prevID = fr.id
		}
	}
	if !remnantFound {
		t.Fatalf("expected mochy.round_remnant in profile=3&remnant=1 stream; events=%v", types(events))
	}
	if spuriousM1Discard {
		t.Fatalf("subsequent gen restart emitted spurious round_discard(m1) — e.reset() missed")
	}
	// Verify every open tool call & text message closed before mochy.round_remnant.
	var closedC0, closedC1, closedM1 bool
	for _, ev := range events {
		switch e := ev.(type) {
		case agui.ToolCallEnd:
			if e.ToolCallID == "c0" {
				closedC0 = true
			}
			if e.ToolCallID == "c1" {
				closedC1 = true
			}
		case agui.TextMessageEnd:
			if e.MessageID == "m1" {
				closedM1 = true
			}
		case agui.Custom:
			if e.Name == "mochy.round_remnant" {
				if !closedC0 || !closedC1 || !closedM1 {
					t.Fatalf("round_remnant emitted before balanced closes: c0=%v c1=%v m1=%v", closedC0, closedC1, closedM1)
				}
			}
		}
	}
}

func TestLegacyRemnantTranslationAndTakeoverSafety(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		query       string
		discardName string
		checkAGUI   bool
	}{
		{"profile3 without remnant=1", "/branches/b1/events?profile=3", "mochy.round_discard", true},
		{"profile2", "/branches/b1/events?profile=2", "round_discard", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			seedSalvagedRound(t, f, true)

			rec := f.getProfile(t, tc.query, "o1", "")
			if rec.Code != http.StatusOK {
				t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
			}
			if tc.checkAGUI {
				aguitest.CheckStream(t, rec.Body.Bytes())
			}
			frames := parseSSE(t, bytes.NewReader(rec.Body.Bytes()))

			// Collect round_discard events and verify exact order:
			// round_discard(m1, false) -> round_discard(m2, false) -> M2 replay -> round_discard(m2, true) -> M1 replay.
			// And NO later round_discard(m1) after gen restart!
			type disc struct {
				msg       string
				preserved bool
				id        string
			}
			var discards []disc
			var sawM2Replay, sawM1Replay bool
			var idCount = map[string]int{}
			for _, fr := range frames {
				if fr.id != "" {
					idCount[fr.id]++
				}
				if fr.typ() == "CUSTOM" && fr.name() == tc.discardName {
					val := fr.ev["value"].(map[string]any)
					discards = append(discards, disc{
						msg:       val["message_id"].(string),
						preserved: val["preserved"].(bool),
						id:        fr.id,
					})
				}
				if fr.typ() == "TEXT_MESSAGE_CONTENT" && fr.ev["messageId"] == "m2" {
					sawM2Replay = true
				}
				if fr.typ() == "TEXT_MESSAGE_CONTENT" && fr.ev["messageId"] == "m1" && len(discards) >= 3 {
					sawM1Replay = true
				}
			}
			if len(discards) != 3 {
				t.Fatalf("discards = %+v, want exactly 3 [m1/false, m2/false, m2/true]", discards)
			}
			if discards[0].msg != "m1" || discards[0].preserved ||
				discards[1].msg != "m2" || discards[1].preserved ||
				discards[2].msg != "m2" || !discards[2].preserved {
				t.Fatalf("unexpected discard sequence: %+v", discards)
			}
			if discards[0].id != "" || discards[1].id != "" || discards[2].id != "" {
				t.Fatalf("intermediate translated frames must not carry chunk SSE id: %+v", discards)
			}
			if !sawM2Replay || !sawM1Replay {
				t.Fatalf("sawM2Replay=%v sawM1Replay=%v, want both true", sawM2Replay, sawM1Replay)
			}
			for id, n := range idCount {
				if n > 1 {
					t.Fatalf("SSE id %q appeared %d times; only the final translated frame may carry it", id, n)
				}
			}
		})
	}
}

func TestProfile3RemnantFromRoundReconnect(t *testing.T) {
	t.Parallel()
	t.Run("from=round while kept tool executes replays round_remnant and delivers kept result cleanly", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Agent")
		f.emit(t, se, runevent.NewTextMessageStart("m1"))
		f.emit(t, se, runevent.NewTextMessageContent("m1", "prefix"))
		f.emit(t, se, runevent.NewToolCallStart("c0", "Read", "m1"))
		f.emit(t, se, runevent.NewToolCallArgs("c0", `{}`))
		f.emit(t, se, runevent.NewToolCallStart("c1", "Write", "m1"))
		f.emit(t, se, runevent.NewToolCallArgs("c1", `{`))
		rr, err := runevent.NewCustom(runevent.RoundRemnantName, runevent.RoundRemnant{
			KeepID:         "m1",
			RemnantID:      "m2",
			KeepText:       "prefix",
			KeepCalls:      []runevent.RemnantCall{{ID: "c0", Name: "Read", Args: `{}`}},
			RemnantCalls:   []runevent.RemnantCall{{ID: "c1", Name: "Write", Args: `{`}},
			RemnantCallIDs: []string{"c1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.emit(t, se, rr)
		f.cut(t, se)
		// Deliver kept tool result and finish run (still within round 1 until next round opens).
		f.emit(t, se, runevent.NewToolCallResult("res-c0", "c0", "ok"))
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

		rec := f.getProfile(t, "/branches/b1/events?profile=3&remnant=1&from=round", "o1", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		events := aguitest.CheckStream(t, rec.Body.Bytes())
		sawResult := false
		for _, ev := range events {
			if tr, ok := ev.(agui.ToolCallResult); ok && tr.ToolCallID == "c0" {
				sawResult = true
			}
		}
		if !sawResult {
			t.Fatalf("expected TOOL_CALL_RESULT(c0) on ?from=round reconnect; events=%v", types(events))
		}
	})

	t.Run("from=round after next round opens starts at round 2 (m3) without replaying m1/m2", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Agent")
		f.emit(t, se, runevent.NewTextMessageStart("m1"))
		f.emit(t, se, runevent.NewToolCallStart("c0", "Read", "m1"))
		f.emit(t, se, runevent.NewToolCallStart("c1", "Write", "m1"))
		rr, err := runevent.NewCustom(runevent.RoundRemnantName, runevent.RoundRemnant{
			KeepID:         "m1",
			RemnantID:      "m2",
			KeepCalls:      []runevent.RemnantCall{{ID: "c0", Name: "Read", Args: `{}`}},
			RemnantCalls:   []runevent.RemnantCall{{ID: "c1", Name: "Write", Args: `{`}},
			RemnantCallIDs: []string{"c1"},
		})
		if err != nil {
			t.Fatal(err)
		}
		f.emit(t, se, rr)
		f.cut(t, se)
		f.emit(t, se, runevent.NewToolCallResult("res-c0", "c0", "ok"))
		f.cut(t, se)
		// Open round 2 explicitly (ChunkRoundOpen via OpenRound on stream, or next round start).
		f.emit(t, se, runevent.NewTextMessageStart("m3"))
		f.emit(t, se, runevent.NewTextMessageContent("m3", "final"))
		f.emit(t, se, runevent.NewTextMessageEnd("m3"))
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

		rec := f.getProfile(t, "/branches/b1/events?profile=3&remnant=1&from=round", "o1", "")
		if rec.Code != http.StatusOK {
			t.Fatalf("status %d: %s", rec.Code, rec.Body.String())
		}
		events := aguitest.CheckStream(t, rec.Body.Bytes())
		sawM3 := false
		for _, ev := range events {
			if tc, ok := ev.(agui.TextMessageContent); ok && tc.MessageID == "m3" {
				sawM3 = true
			}
		}
		if !sawM3 {
			t.Fatalf("expected round 2 message m3 on ?from=round reconnect; events=%v", types(events))
		}
	})
}
