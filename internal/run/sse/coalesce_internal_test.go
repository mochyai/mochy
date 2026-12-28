package sse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"iter"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/httpkit"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/agui"
	runapp "github.com/mochyai/mochy/internal/run/app"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// countingRecorder wraps httptest.ResponseRecorder to record every Flush call
// and the byte size written before each flush.
type countingRecorder struct {
	*httptest.ResponseRecorder
	mu          sync.Mutex
	flushes     int
	flushChunks []int
	sinceFlush  int
}

func newCountingRecorder() *countingRecorder {
	return &countingRecorder{ResponseRecorder: httptest.NewRecorder()}
}

func (r *countingRecorder) Write(p []byte) (int, error) {
	r.mu.Lock()
	r.sinceFlush += len(p)
	r.mu.Unlock()
	return r.ResponseRecorder.Write(p)
}

func (r *countingRecorder) Flush() {
	r.mu.Lock()
	r.flushes++
	r.flushChunks = append(r.flushChunks, r.sinceFlush)
	r.sinceFlush = 0
	r.mu.Unlock()
	r.ResponseRecorder.Flush()
}

func (r *countingRecorder) flushCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.flushes
}

// failAfterNWriter fails Write once writes > allowWrites so tests can trigger
// deterministic httpkit.ErrWrite during exit flush.
type failAfterNWriter struct {
	header      http.Header
	code        int
	allowWrites int
	writes      int
	failErr     error
	body        bytes.Buffer
}

func (w *failAfterNWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *failAfterNWriter) WriteHeader(code int) { w.code = code }

func (w *failAfterNWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes > w.allowWrites {
		return 0, w.failErr
	}
	return w.body.Write(p)
}

func (w *failAfterNWriter) Flush() {}

func mustDataChunk(t *testing.T, seq int64, round int, ev runevent.Event) execdomain.Chunk {
	t.Helper()
	b, err := json.Marshal(ev)
	if err != nil {
		t.Fatal(err)
	}
	return execdomain.Chunk{Seq: seq, Gen: 1, Round: round, Kind: execdomain.ChunkData, Payload: b}
}

func decodeFrames3(t *testing.T, raw []byte) []string {
	t.Helper()
	var frames []string
	for f, ferr := range agui.ReadFrames(bytes.NewReader(raw)) {
		if ferr != nil {
			t.Fatal(ferr)
		}
		e, derr := agui.Decode(f.Data)
		if derr != nil {
			t.Fatal(derr)
		}
		s := f.ID + " " + string(e.EventType())
		if c, ok := e.(agui.Custom); ok {
			s += ":" + strings.TrimPrefix(c.Name, customPrefix)
		}
		frames = append(frames, s)
	}
	return frames
}

func followItems(items []execapp.FollowItem, endErr error) func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error] {
	return func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error] {
		return func(yield func(execapp.FollowItem, error) bool) {
			for _, it := range items {
				if !yield(it, nil) {
					return
				}
			}
			if endErr != nil {
				yield(execapp.FollowItem{}, endErr)
			}
		}
	}
}

func TestProfile3CoalescesBatchAndRespectsCap(t *testing.T) {
	t.Parallel()

	t.Run("MoreInBatch merges small deltas into one flush", func(t *testing.T) {
		chunks := []execdomain.Chunk{
			{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
			mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
		}
		for i := range 20 {
			chunks = append(chunks, mustDataChunk(t, int64(3+i), 1, runevent.NewTextMessageContent("m1", "x")))
		}
		chunks = append(chunks,
			mustDataChunk(t, 23, 1, runevent.NewTextMessageEnd("m1")),
			execdomain.Chunk{Seq: 24, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
		)
		items := make([]execapp.FollowItem, len(chunks))
		for i := range chunks {
			inBatch := i+1 < len(chunks)
			items[i] = execapp.FollowItem{Chunk: &chunks[i], More: inBatch, MoreInBatch: inBatch}
		}

		rec := newCountingRecorder()
		h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		out := newWriter(t.Context(), rec, logicalclock.New(time.Unix(0, 0)), profile3)
		if err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{}, Fresh(), false, followItems(items, nil)); err != nil {
			t.Fatal(err)
		}
		frames := decodeFrames3(t, rec.Body.Bytes())
		if len(frames) != 23 {
			t.Fatalf("frames = %d, want 23", len(frames))
		}
		// StartSSE (1) + single coalesced batch flush before ChunkSeal (1) + terminal RUN_FINISHED (1) = 3 flushes.
		if got := rec.flushCount(); got != 3 {
			t.Fatalf("flushes = %d, want 3 (chunks=%v)", got, rec.flushChunks)
		}
	})

	t.Run("More=true MoreInBatch=false flushes at batch boundary before next read", func(t *testing.T) {
		batch1 := []execdomain.Chunk{
			{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
			mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
			mustDataChunk(t, 3, 1, runevent.NewTextMessageContent("m1", "a")),
		}
		batch2 := []execdomain.Chunk{
			mustDataChunk(t, 4, 1, runevent.NewTextMessageContent("m1", "b")),
			mustDataChunk(t, 5, 1, runevent.NewTextMessageEnd("m1")),
			{Seq: 6, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
		}
		rec := newCountingRecorder()
		var flushesBeforeBatch2 int
		follow := func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error] {
			return func(yield func(execapp.FollowItem, error) bool) {
				for i := range batch1 {
					inBatch := i+1 < len(batch1)
					// More is true across the batch boundary, MoreInBatch is false on batch1's last item.
					if !yield(execapp.FollowItem{Chunk: &batch1[i], More: true, MoreInBatch: inBatch}, nil) {
						return
					}
				}
				flushesBeforeBatch2 = rec.flushCount()
				for i := range batch2 {
					inBatch := i+1 < len(batch2)
					if !yield(execapp.FollowItem{Chunk: &batch2[i], More: inBatch, MoreInBatch: inBatch}, nil) {
						return
					}
				}
			}
		}
		h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		out := newWriter(t.Context(), rec, logicalclock.New(time.Unix(0, 0)), profile3)
		if err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{}, Fresh(), false, follow); err != nil {
			t.Fatal(err)
		}
		// StartSSE (1) + batch1 flushed when MoreInBatch=false (1) => 2 before batch2 begins.
		if flushesBeforeBatch2 != 2 {
			t.Fatalf("flushes before batch2 = %d, want 2 (chunks=%v)", flushesBeforeBatch2, rec.flushChunks)
		}
		// Plus batch2 flush before ChunkSeal (1) + terminal RUN_FINISHED (1) => 4 total.
		if got := rec.flushCount(); got != 4 {
			t.Fatalf("total flushes = %d, want 4 (chunks=%v)", got, rec.flushChunks)
		}
	})

	t.Run("MoreInBatch false flushes each chunk immediately", func(t *testing.T) {
		chunks := []execdomain.Chunk{
			{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
			mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
			mustDataChunk(t, 3, 1, runevent.NewTextMessageContent("m1", "a")),
			mustDataChunk(t, 4, 1, runevent.NewTextMessageContent("m1", "b")),
			mustDataChunk(t, 5, 1, runevent.NewTextMessageContent("m1", "c")),
			execdomain.Chunk{Seq: 6, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
		}
		items := make([]execapp.FollowItem, len(chunks))
		for i := range chunks {
			items[i] = execapp.FollowItem{Chunk: &chunks[i], More: false, MoreInBatch: false}
		}

		rec := newCountingRecorder()
		h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		out := newWriter(t.Context(), rec, logicalclock.New(time.Unix(0, 0)), profile3)
		if err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{}, Fresh(), false, followItems(items, nil)); err != nil {
			t.Fatal(err)
		}
		// StartSSE (1) + 4 data frames (4) + closeAll TEXT_MESSAGE_END (1) + terminal (1) = 7.
		if got := rec.flushCount(); got != 7 {
			t.Fatalf("flushes = %d, want 7 (chunks=%v)", got, rec.flushChunks)
		}
	})

	t.Run("exact 16 KiB boundary and oversized frame never grow cap past maxCoalesceBytes", func(t *testing.T) {
		var written [][]byte
		e := &encoder{
			p3: true,
			frame: func(b []byte) error {
				written = append(written, append([]byte(nil), b...))
				return nil
			},
		}
		e.write = e.appendFrame3

		// Measure exact encoded frame overhead for delta payload sizing.
		probe, err := appendEvent3(nil, "1.1", runevent.NewTextMessageContent("m1", ""))
		if err != nil {
			t.Fatal(err)
		}
		overhead := len(probe)
		firstPayload := strings.Repeat("a", 8000-overhead)
		exactFitPayload := strings.Repeat("b", maxCoalesceBytes-8000-overhead)

		// Frame 1 (8000 B) + Frame 2 (8384 B) == exactly 16384 B: fits in one buffer without flushing yet.
		if err := e.appendFrame3("1.1", runevent.NewTextMessageContent("m1", firstPayload)); err != nil {
			t.Fatal(err)
		}
		if err := e.appendFrame3("1.2", runevent.NewTextMessageContent("m1", exactFitPayload)); err != nil {
			t.Fatal(err)
		}
		if len(written) != 0 || len(e.buf) != maxCoalesceBytes || cap(e.buf) != maxCoalesceBytes {
			t.Fatalf("at exact cap: written=%d len=%d cap=%d, want 0/%d/%d", len(written), len(e.buf), cap(e.buf), maxCoalesceBytes, maxCoalesceBytes)
		}

		// Any additional byte triggers a flush of the exact 16 KiB buffer before buffering the next frame.
		if err := e.appendFrame3("1.3", runevent.NewTextMessageContent("m1", "x")); err != nil {
			t.Fatal(err)
		}
		if len(written) != 1 || len(written[0]) != maxCoalesceBytes {
			t.Fatalf("after +1 frame: written=%d len[0]=%d, want 1/%d", len(written), len(written[0]), maxCoalesceBytes)
		}

		// Varied sizes + oversized frame (>16 KiB) flushes prior buffer and writes directly without growing cap(e.buf).
		big := strings.Repeat("z", maxCoalesceBytes+1024)
		if err := e.appendFrame3("1.4", runevent.NewTextMessageContent("m1", big)); err != nil {
			t.Fatal(err)
		}
		if err := e.flushBuf(); err != nil {
			t.Fatal(err)
		}
		if len(written) != 3 {
			t.Fatalf("total writes = %d, want 3 (exact16KiB, small, oversized)", len(written))
		}
		if cap(e.buf) != maxCoalesceBytes {
			t.Fatalf("e.buf cap = %d, want strictly %d", cap(e.buf), maxCoalesceBytes)
		}
	})
}

func TestEncoderUpdatesRoundAcrossAfterResult(t *testing.T) {
	t.Parallel()
	meta, err := runevent.NewCustom(runevent.ToolResultMetadataName, runevent.ToolResultMetadata{
		ToolCallID: "c1",
		WebFetch:   json.RawMessage(`{"host":"e.x"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	var frames []string
	e := &encoder{
		p3:   true,
		more: true,
		write: func(id string, ev any) error {
			b, err := appendEvent3(nil, id, ev)
			if err != nil {
				return err
			}
			frames = append(frames, decodeFrames3(t, b)...)
			return nil
		},
	}

	// Open call and hold ToolCallResult in round 1.
	for _, c := range []execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		mustDataChunk(t, 2, 1, runevent.NewToolCallStart("c1", "Read", "m1")),
		mustDataChunk(t, 3, 1, runevent.NewToolCallEnd("c1")),
		mustDataChunk(t, 4, 1, runevent.NewToolCallResult("n1", "c1", "ok")),
	} {
		if err := e.chunk(c, fmt.Sprintf("1.%d", c.Seq)); err != nil {
			t.Fatal(err)
		}
	}
	if e.held == nil || e.round != 1 {
		t.Fatalf("before afterResult: held=%v round=%d, want non-nil/1", e.held, e.round)
	}

	// Feed tool_result_metadata carrying Round=2 directly into afterResult, with NO subsequent ChunkData.
	if err := e.chunk(mustDataChunk(t, 5, 2, meta), "1.5"); err != nil {
		t.Fatal(err)
	}
	if e.round != 2 {
		t.Fatalf("e.round immediately after afterResult = %d, want 2", e.round)
	}

	// Verify restart behavior right after afterResult: a round-2 takeover while a message is open
	// must discard rather than mistakenly seeing round 2 > stale round 1.
	e.msg = "m1"
	if err := e.chunk(execdomain.Chunk{Seq: 6, Gen: 2, Round: 2, Kind: execdomain.ChunkGenStart}, "2.6"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(strings.Join(frames, ","), "2.6 CUSTOM:"+RoundDiscardName) {
		t.Fatalf("expected round_discard on gen 2 round 2 restart, got frames: %v", frames)
	}
}

func TestProfile3FlushesBeforeCloseAllAndTerminal(t *testing.T) {
	t.Parallel()

	t.Run("ChunkSeal orders buffered deltas then closeAll then RUN_FINISHED", func(t *testing.T) {
		chunks := []execdomain.Chunk{
			{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
			mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
			mustDataChunk(t, 3, 1, runevent.NewTextMessageContent("m1", "hi")),
			{Seq: 4, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
		}
		items := make([]execapp.FollowItem, len(chunks))
		for i := range chunks {
			inBatch := i+1 < len(chunks)
			items[i] = execapp.FollowItem{Chunk: &chunks[i], More: inBatch, MoreInBatch: inBatch}
		}
		got, err := run3(t, Fresh(), followItems(items, nil))
		if err != nil {
			t.Fatal(err)
		}
		want := "1.2 TEXT_MESSAGE_START,1.3 TEXT_MESSAGE_CONTENT, TEXT_MESSAGE_END,1.4 RUN_FINISHED"
		if strings.Join(got, ",") != want {
			t.Fatalf("frames = %q, want %q", strings.Join(got, ","), want)
		}
	})

	t.Run("undecodable chunk orders buffered deltas then closeAll then RUN_ERROR", func(t *testing.T) {
		chunks := []execdomain.Chunk{
			{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
			mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
			mustDataChunk(t, 3, 1, runevent.NewTextMessageContent("m1", "hi")),
			{Seq: 4, Gen: 1, Round: 1, Kind: execdomain.ChunkData, Payload: []byte("{bad-json")},
		}
		items := make([]execapp.FollowItem, len(chunks))
		for i := range chunks {
			inBatch := i+1 < len(chunks)
			items[i] = execapp.FollowItem{Chunk: &chunks[i], More: inBatch, MoreInBatch: inBatch}
		}
		got, err := run3(t, Fresh(), followItems(items, nil))
		if err != nil {
			t.Fatal(err)
		}
		want := "1.2 TEXT_MESSAGE_START,1.3 TEXT_MESSAGE_CONTENT, TEXT_MESSAGE_END, RUN_ERROR"
		if strings.Join(got, ",") != want {
			t.Fatalf("frames = %q, want %q", strings.Join(got, ","), want)
		}
	})
}

func TestProfile3FlushesBufferedFramesOnErrorExit(t *testing.T) {
	t.Parallel()
	chunks := []execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
		mustDataChunk(t, 3, 1, runevent.NewTextMessageContent("m1", "partial")),
	}
	items := make([]execapp.FollowItem, len(chunks))
	for i := range chunks {
		// Keep MoreInBatch true so frames stay buffered until follow errors out.
		items[i] = execapp.FollowItem{Chunk: &chunks[i], More: true, MoreInBatch: true}
	}

	rec := newCountingRecorder()
	h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	out := newWriter(t.Context(), rec, logicalclock.New(time.Unix(0, 0)), profile3)
	err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{}, Fresh(), false, followItems(items, context.Canceled))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("streamRun err = %v, want context.Canceled", err)
	}
	// Simulate events() emitting stream_reset right after streamRun returns.
	if err := out.event("", runevent.Event{Type: runevent.Custom, Name: StreamResetName}); err != nil {
		t.Fatal(err)
	}
	got := decodeFrames3(t, rec.Body.Bytes())
	want := "1.2 TEXT_MESSAGE_START,1.3 TEXT_MESSAGE_CONTENT, CUSTOM:" + StreamResetName
	if strings.Join(got, ",") != want {
		t.Fatalf("frames = %q, want %q", strings.Join(got, ","), want)
	}
}

func TestProfile3ErrorExitFlushPrecedence(t *testing.T) {
	t.Parallel()
	chunks := []execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
		mustDataChunk(t, 3, 1, runevent.NewTextMessageContent("m1", "buffered")),
	}
	items := make([]execapp.FollowItem, len(chunks))
	for i := range chunks {
		items[i] = execapp.FollowItem{Chunk: &chunks[i], More: true, MoreInBatch: true}
	}

	t.Run("ErrWrite during exit flush overrides follow error", func(t *testing.T) {
		fw := &failAfterNWriter{allowWrites: 0, failErr: errors.New("broken pipe")}
		h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		out := newWriter(t.Context(), fw, logicalclock.New(time.Unix(0, 0)), profile3)
		followErr := errors.New("store read failed")
		err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{}, Fresh(), false, followItems(items, followErr))
		if !errors.Is(err, httpkit.ErrWrite) {
			t.Fatalf("streamRun err = %v, want httpkit.ErrWrite", err)
		}
		// Only one write attempt happened (the single exit flush; no double-flush).
		if fw.writes != 1 {
			t.Fatalf("write attempts = %d, want 1", fw.writes)
		}
	})

	t.Run("non-ErrWrite flush error logs warning and preserves follow error", func(t *testing.T) {
		var logBuf bytes.Buffer
		log := slog.New(slog.NewTextHandler(&logBuf, nil))
		flushCalls := 0
		nonWriteErr := errors.New("unexpected sink failure")
		followErr := errors.New("store read failed")
		e := &encoder{
			p3: true,
			frame: func([]byte) error {
				flushCalls++
				return nonWriteErr
			},
		}
		e.write = e.appendFrame3
		if err := e.appendFrame3("1.2", runevent.NewTextMessageStart("m1")); err != nil {
			t.Fatal(err)
		}
		// Mirror streamRun's deferred exit handler directly for non-ErrWrite sink failure.
		retErr := followErr
		if ferr := e.flushBuf(); ferr != nil {
			if errors.Is(ferr, httpkit.ErrWrite) {
				retErr = ferr
			} else if retErr == nil {
				retErr = ferr
			} else {
				log.WarnContext(context.Background(), "run/sse: flush coalesced frames on exit", "exec", "r1", "err", ferr)
			}
		}
		if !errors.Is(retErr, followErr) {
			t.Fatalf("retErr = %v, want %v", retErr, followErr)
		}
		if flushCalls != 1 {
			t.Fatalf("flushCalls = %d, want 1", flushCalls)
		}
		// Second flushBuf is a no-op (e.buf was cleared after the single flush attempt).
		if err := e.flushBuf(); err != nil || flushCalls != 1 {
			t.Fatalf("second flushBuf = %v calls=%d, want nil/1", err, flushCalls)
		}
		if !strings.Contains(logBuf.String(), "unexpected sink failure") {
			t.Fatalf("expected warning log containing flush error, got %q", logBuf.String())
		}
	})
}

func TestProfile3FlushesTrackedToolStartBeforeProgress(t *testing.T) {
	t.Parallel()
	chunks := []execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		// Non-tracked tool stays coalesced in the batch.
		mustDataChunk(t, 2, 1, runevent.NewToolCallStart("c-read", "Read", "m1")),
		// Tracked sub-agent tool flushes buffered frames immediately before prog.open.
		mustDataChunk(t, 3, 1, runevent.NewToolCallStart("c-agent", runapp.AgentTool, "m1")),
		mustDataChunk(t, 4, 1, runevent.NewTextMessageContent("m1", "after")),
	}
	rec := newCountingRecorder()
	var flushesAfterChunk []int
	follow := func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error] {
		return func(yield func(execapp.FollowItem, error) bool) {
			for i := range chunks {
				if !yield(execapp.FollowItem{Chunk: &chunks[i], More: true, MoreInBatch: true}, nil) {
					return
				}
				flushesAfterChunk = append(flushesAfterChunk, rec.flushCount())
			}
			yield(execapp.FollowItem{Chunk: &execdomain.Chunk{
				Seq: 5, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal,
				Outcome: execdomain.Outcome{Status: execdomain.Completed},
			}}, nil)
		}
	}

	h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	out := newWriter(t.Context(), rec, logicalclock.New(time.Unix(0, 0)), profile3)
	if err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{}, Fresh(), false, follow); err != nil {
		t.Fatal(err)
	}
	if len(flushesAfterChunk) != 4 || flushesAfterChunk[1] != 1 || flushesAfterChunk[2] != 2 || flushesAfterChunk[3] != 2 {
		t.Fatalf("flushesAfterChunk = %v, want [1 1 2 2]", flushesAfterChunk)
	}
}

func TestProfile2DoesNotCoalesceAndPreservesGoldenBytes(t *testing.T) {
	t.Parallel()
	chunks := []execdomain.Chunk{
		{Seq: 1, Gen: 1, Round: 1, Kind: execdomain.ChunkGenStart},
		mustDataChunk(t, 2, 1, runevent.NewTextMessageStart("m1")),
		mustDataChunk(t, 3, 1, runevent.NewTextMessageContent("m1", "a")),
		mustDataChunk(t, 4, 1, runevent.NewTextMessageContent("m1", "b")),
		mustDataChunk(t, 5, 1, runevent.NewTextMessageEnd("m1")),
		{Seq: 6, Gen: 1, Round: 1, Kind: execdomain.ChunkSeal, Outcome: execdomain.Outcome{Status: execdomain.Completed}},
	}
	items := make([]execapp.FollowItem, len(chunks))
	for i := range chunks {
		inBatch := i+1 < len(chunks)
		items[i] = execapp.FollowItem{Chunk: &chunks[i], More: inBatch, MoreInBatch: inBatch}
	}

	fixedTime := time.UnixMilli(1700000000000)
	rec := newCountingRecorder()
	h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	out := newWriter(t.Context(), rec, logicalclock.New(fixedTime), profile2)
	if err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{Thread: "t1", Run: "run-1"}, Fresh(), false, followItems(items, nil)); err != nil {
		t.Fatal(err)
	}
	// StartSSE (1) + 4 data frames (4) + RUN_FINISHED (1) = 6 flushes (no coalescing on profile 2).
	if got := rec.flushCount(); got != 6 {
		t.Fatalf("profile 2 flushes = %d, want 6", got)
	}
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	wantBody := strings.Join([]string{
		`id: 1.2` + "\n" + `data: {"timestamp":1700000000000,"type":"TEXT_MESSAGE_START","messageId":"m1","role":"assistant"}` + "\n\n",
		`id: 1.3` + "\n" + `data: {"timestamp":1700000000000,"type":"TEXT_MESSAGE_CONTENT","messageId":"m1","delta":"a"}` + "\n\n",
		`id: 1.4` + "\n" + `data: {"timestamp":1700000000000,"type":"TEXT_MESSAGE_CONTENT","messageId":"m1","delta":"b"}` + "\n\n",
		`id: 1.5` + "\n" + `data: {"timestamp":1700000000000,"type":"TEXT_MESSAGE_END","messageId":"m1"}` + "\n\n",
		`id: 1.6` + "\n" + `data: {"timestamp":1700000000000,"type":"RUN_FINISHED","threadId":"t1","runId":"run-1"}` + "\n\n",
	}, "")
	if rec.Body.String() != wantBody {
		t.Fatalf("profile 2 body mismatch:\ngot:\n%s\nwant:\n%s", rec.Body.String(), wantBody)
	}
}
