package sse

import (
	"context"
	"iter"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
)

// Plan describes where a stream opens and replays from. Chunks before
// ShowFrom are decoded silently from Cursor so the encoder's open block state
// matches the original stream. A resumed stream carries ResumeCursor and
// LiveCursor (plus RoundAfter for ?from=round) and emits CUSTOM replay_end
// once LiveSeq has been shown. Lost signals a voided/evicted cursor (emit
// RUN_STARTED without LiveCursor then end cleanly); Done signals a cursor already
// past the Seal of a completed execution (return 404).
type Plan struct {
	Cursor       kernel.Cursor
	ShowFrom     int64
	Resumed      bool
	ResumeCursor string
	LiveCursor   string
	LiveSeq      int64
	RoundAfter   kernel.NodeID
	Lost         bool
	Done         bool

	// genStart and roundMark bound the gen's chunks before the round mark
	// that settle scans for the previous round's commit boundary.
	genStart, roundMark int64
}

// Fresh shows the entire stream from seq 1 with no resume metadata.
func Fresh() Plan { return Plan{ShowFrom: 1} }

// ResumeCursor plans a reconnect after Last-Event-ID / ?cursor= cur.
func ResumeCursor(h execdomain.StreamHead, cur kernel.Cursor) Plan {
	p := Plan{Resumed: true, ResumeCursor: FormatCursor(cur)}
	if cur.Offset == 0 {
		p.ShowFrom = 1
		if h.Sealed && !h.HasDataBefore(h.SealSeq) {
			p.Done = true
			return p
		}
		p.LiveSeq = h.Tail
		p.LiveCursor = seqCursor(h, p.LiveSeq)
		return p
	}
	if cur.Offset > h.Tail {
		if h.Sealed {
			p.Done = true
			return p
		}
		if cur.Gen != h.Gen {
			p.Lost = true
			return p
		}
		p.ShowFrom = cur.Offset + 1
		p.LiveSeq = cur.Offset
		p.LiveCursor = FormatCursor(cur)
		p.Cursor = h.PrimeCursor(p.ShowFrom)
		return p
	}
	c, ok := h.CursorAt(cur.Offset)
	if !ok || (cur.Gen > 0 && c.Gen != cur.Gen) {
		p.Lost = true
		return p
	}
	p.ShowFrom = cur.Offset + 1
	if h.Sealed && p.ShowFrom > h.SealSeq {
		p.Done = true
		return p
	}
	p.LiveSeq = max(h.Tail, p.ShowFrom-1)
	p.LiveCursor = seqCursor(h, p.LiveSeq)
	p.Cursor = h.PrimeCursor(p.ShowFrom)
	return p
}

// ResumeRound plans ?from=round: start at the current round mark and report
// the node committed immediately before it. settle moves ShowFrom back to the
// previous round's commit boundary so intermediate tool results are shown.
func ResumeRound(h execdomain.StreamHead) Plan {
	mark := h.RoundStart(h.Tail + 1)
	liveSeq := max(h.Tail, mark-1)
	p := Plan{
		Resumed:      true,
		ShowFrom:     mark,
		ResumeCursor: seqCursor(h, mark-1),
		LiveSeq:      liveSeq,
		LiveCursor:   seqCursor(h, liveSeq),
	}
	if h.Sealed && (mark >= h.SealSeq || !h.HasDataBefore(h.SealSeq)) {
		p.Done = true
		return p
	}
	p.Cursor = h.PrimeCursor(mark)
	if h.LastRound.Seq == mark {
		p.RoundAfter = h.LastRound.After
		if g := genStartBefore(h, mark); g < mark {
			p.Cursor, p.genStart, p.roundMark = h.PrimeCursor(g), g, mark
		}
	}
	return p
}

// settle moves a ?from=round plan's ShowFrom back to right after the previous
// round's commit closed every open stream, so tool results emitted between
// that commit and the next ChunkRound are included in the replay.
func settle(ctx context.Context, p Plan, h execdomain.StreamHead, follow func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error]) Plan {
	if p.roundMark == 0 {
		return p
	}
	e := &encoder{silent: true}
	settled := p.genStart
	for it, err := range follow(ctx, p.Cursor) {
		if err != nil || it.Chunk == nil {
			return p
		}
		c := *it.Chunk
		if c.Seq >= p.roundMark {
			if !e.busy() {
				p.ShowFrom = settled + 1
				p.ResumeCursor = seqCursor(h, settled)
			}
			return p
		}
		busy := e.busy()
		if e.chunk(c, "") != nil {
			return p
		}
		if busy && !e.busy() {
			settled = c.Seq
		}
	}
	return p
}

func genStartBefore(h execdomain.StreamHead, seq int64) int64 {
	start := int64(1)
	for _, g := range h.GenStarts {
		if g.Seq < seq {
			start = g.Seq
		}
	}
	return start
}

func seqCursor(h execdomain.StreamHead, seq int64) string {
	if seq <= 0 {
		return FormatCursor(kernel.Cursor{})
	}
	if c, ok := h.CursorAt(seq); ok {
		return FormatCursor(c)
	}
	return FormatCursor(kernel.Cursor{Gen: h.Gen, Offset: seq})
}
