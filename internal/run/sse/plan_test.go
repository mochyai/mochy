package sse

import (
	"testing"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/runevent"
)

func TestParseAndFormatCursor(t *testing.T) {
	t.Parallel()
	c, err := ParseCursor("")
	if err != nil || c != (kernel.Cursor{}) {
		t.Fatalf("empty = (%+v, %v)", c, err)
	}
	c, err = ParseCursor("2.15")
	if err != nil || c != (kernel.Cursor{Gen: 2, Offset: 15}) || FormatCursor(c) != "2.15" {
		t.Fatalf("valid = (%+v, %v)", c, err)
	}
	for _, bad := range []string{"abc", "1", "-1.2", "1.-2", "1.2.3", ".1", "1."} {
		if _, err := ParseCursor(bad); err == nil {
			t.Errorf("ParseCursor(%q) succeeded, want error", bad)
		}
	}
}

func TestResumeCursor(t *testing.T) {
	t.Parallel()
	h := execdomain.Fold([]execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		{Seq: 4, Gen: 1, Round: 2, Kind: execdomain.ChunkRound, After: "m1"},
	}, &execdomain.Chunk{Seq: 6, Gen: 1, Round: 2, Kind: execdomain.ChunkData})

	// Resume mid-stream after chunk 3.
	p := ResumeCursor(h, kernel.Cursor{Gen: 1, Offset: 3})
	if !p.Resumed || p.Done || p.Lost || p.ShowFrom != 4 || p.ResumeCursor != "1.3" || p.LiveCursor != "1.6" || p.LiveSeq != 6 {
		t.Fatalf("mid-stream plan = %+v", p)
	}

	// Live-ahead cursor on current gen is accepted.
	p = ResumeCursor(h, kernel.Cursor{Gen: 1, Offset: 8})
	if !p.Resumed || p.Done || p.Lost || p.ShowFrom != 9 || p.LiveCursor != "1.8" || p.LiveSeq != 8 {
		t.Fatalf("live-ahead plan = %+v", p)
	}

	// Live-ahead cursor on wrong gen is lost.
	if p = ResumeCursor(h, kernel.Cursor{Gen: 2, Offset: 8}); !p.Lost {
		t.Fatalf("wrong-gen live-ahead = %+v, want Lost", p)
	}

	// Voided cursor after gen 2 restarts round 2.
	h2 := h.Apply(execdomain.Chunk{Seq: 7, Gen: 2, Round: 2, Kind: execdomain.ChunkGenStart})
	if p = ResumeCursor(h2, kernel.Cursor{Gen: 1, Offset: 5}); !p.Lost {
		t.Fatalf("voided cursor = %+v, want Lost", p)
	}

	// Sealed stream: cursor before seal still replays terminal; cursor at/past seal is Done.
	sealed := h.Apply(execdomain.Chunk{Seq: 7, Gen: 1, Round: 2, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}})
	if p = ResumeCursor(sealed, kernel.Cursor{Gen: 1, Offset: 6}); p.Done || p.Lost || p.ShowFrom != 7 {
		t.Fatalf("cursor before seal = %+v, want ShowFrom=7 !Done", p)
	}
	if p = ResumeCursor(sealed, kernel.Cursor{Gen: 1, Offset: 7}); !p.Done {
		t.Fatalf("cursor at seal = %+v, want Done", p)
	}
	if p = ResumeCursor(sealed, kernel.Cursor{Gen: 1, Offset: 9}); !p.Done {
		t.Fatalf("cursor past seal = %+v, want Done", p)
	}
	// Cursor 0 on a sealed stream with events replays from 1; on an empty sealed
	// stream (GenStart + Seal only, or Seal at seq 1) it is Done.
	if p = ResumeCursor(sealed, kernel.Cursor{}); p.Done || !p.Resumed || p.ShowFrom != 1 || p.LiveSeq != 7 {
		t.Fatalf("zero cursor on sealed-with-data = %+v, want Resumed !Done LiveSeq=7", p)
	}
	genAndSeal := execdomain.Fold([]execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		{Seq: 2, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
	}, nil)
	if p = ResumeCursor(genAndSeal, kernel.Cursor{}); !p.Done {
		t.Fatalf("zero cursor on empty GenStart+Seal = %+v, want Done", p)
	}
	onlySeal := execdomain.Fold([]execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
	}, nil)
	if p = ResumeCursor(onlySeal, kernel.Cursor{}); !p.Done {
		t.Fatalf("zero cursor on empty Seal = %+v, want Done", p)
	}
}

func TestResumeRound(t *testing.T) {
	t.Parallel()
	h := execdomain.Fold([]execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		{Seq: 5, Gen: 1, Round: 2, Kind: execdomain.ChunkRound, After: "m1"},
	}, &execdomain.Chunk{Seq: 7, Gen: 1, Round: 2, Kind: execdomain.ChunkData})

	p := ResumeRound(h)
	if !p.Resumed || p.Done || p.ShowFrom != 5 || p.RoundAfter != "m1" || p.LiveSeq != 7 || p.genStart != 1 || p.roundMark != 5 {
		t.Fatalf("round plan = %+v", p)
	}

	// Sealed stream with Seal right at Seq 1 (no round content) is Done.
	emptySealed := execdomain.Fold([]execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
	}, nil)
	if p = ResumeRound(emptySealed); !p.Done {
		t.Fatalf("empty sealed round plan = %+v, want Done", p)
	}
}

func TestTerminalEvents(t *testing.T) {
	t.Parallel()
	comp := Terminal(execdomain.Outcome{Status: execdomain.Completed}, "t1", "r1")
	if comp.Type != runevent.RunFinished || comp.ThreadID != "t1" || comp.RunID != "r1" {
		t.Fatalf("completed = %+v", comp)
	}

	// Cancelled MUST emit RUN_ERROR(cancelled), never RUN_FINISHED.
	canc := Terminal(execdomain.Outcome{Status: execdomain.Cancelled, Reason: "user_stop"}, "t1", "r1")
	if canc.Type != runevent.RunError || canc.Code != CodeCancelled || canc.Message != cancelledText {
		t.Fatalf("cancelled = %+v, want RUN_ERROR(cancelled)", canc)
	}

	intr := Terminal(execdomain.Outcome{Status: execdomain.Interrupted, Reason: "lost"}, "t1", "r1")
	if intr.Type != runevent.RunError || intr.Code != runevent.FailureInterrupted || intr.Message != "lost" {
		t.Fatalf("interrupted = %+v", intr)
	}

	fail := Terminal(execdomain.Outcome{Status: execdomain.Failed, FailureKind: runevent.FailureRateLimited, Reason: "429"}, "t1", "r1")
	if fail.Type != runevent.RunError || fail.Code != runevent.FailureRateLimited || fail.Message != "429" {
		t.Fatalf("failed = %+v", fail)
	}

	defFail := Terminal(execdomain.Outcome{Status: execdomain.Failed, Reason: "oops"}, "t1", "r1")
	if defFail.Type != runevent.RunError || defFail.Code != runevent.FailureInternal || defFail.Message != "oops" {
		t.Fatalf("default failed = %+v", defFail)
	}
}
