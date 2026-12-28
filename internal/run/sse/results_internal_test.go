package sse

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"iter"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/agui"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
)

// followOf yields cs as one Follow batch, each chunk with More set but the
// last, then end: an error, or nil for a reset without a chunk, unless
// end is errNoEnd.
func followOf(cs []execdomain.Chunk, end error) func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error] {
	return func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error] {
		return func(yield func(execapp.FollowItem, error) bool) {
			for i := range cs {
				if !yield(execapp.FollowItem{Chunk: &cs[i], More: i+1 < len(cs) || end != errNoEnd}, nil) {
					return
				}
			}
			switch {
			case end == errNoEnd:
			case end == nil:
				yield(execapp.FollowItem{Reset: true}, nil)
			default:
				yield(execapp.FollowItem{}, end)
			}
		}
	}
}

var errNoEnd = errors.New("no end")

// stored is the chunks of a run whose call c1 has its result at seq 4,
// then more.
func stored(t *testing.T, more ...runevent.Event) []execdomain.Chunk {
	t.Helper()
	evs := append([]runevent.Event{runevent.NewToolCallStart("c1", "Read", "m1"), runevent.NewToolCallEnd("c1"),
		runevent.NewToolCallResult("n1", "c1", "ok")}, more...)
	cs := []execdomain.Chunk{{Seq: 1, Gen: 1, Kind: execdomain.ChunkGenStart}}
	for _, ev := range evs {
		b, err := json.Marshal(ev)
		if err != nil {
			t.Fatal(err)
		}
		cs = append(cs, execdomain.Chunk{Seq: int64(len(cs) + 1), Gen: 1, Kind: execdomain.ChunkData, Payload: b})
	}
	return cs
}

// run3 streams follow in profile 3 under plan and returns the frames
// written as "id type[:name]", and what streamRun returned.
func run3(t *testing.T, plan Plan, follow func(context.Context, kernel.Cursor) iter.Seq2[execapp.FollowItem, error]) ([]string, error) {
	t.Helper()
	h := &handler{log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	rec := httptest.NewRecorder()
	out := newWriter(t.Context(), rec, logicalclock.New(time.Unix(0, 0)), profile3)
	err := h.streamRun(context.Background(), out, kernel.Principal{Owner: "o1"}, "r1", startedMeta{}, plan, false, follow)
	var frames []string
	for f, ferr := range agui.ReadFrames(bytes.NewReader(rec.Body.Bytes())) {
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
	return frames, err
}

// When the live cursor a resumed stream promised is a result an older log
// sent before its metadata, the result goes out under its own id, then
// replay_end, then the metadata on its own.
func TestHeldResultAtTheLiveCursorGoesOutBeforeReplayEnd(t *testing.T) {
	t.Parallel()
	m, err := runevent.NewCustom(runevent.ToolResultMetadataName, runevent.ToolResultMetadata{ToolCallID: "c1",
		WebFetch: json.RawMessage(`{"host":"e.x"}`)})
	if err != nil {
		t.Fatal(err)
	}
	cs := append(stored(t, m), execdomain.Chunk{Seq: 6, Gen: 1, Kind: execdomain.ChunkSeal,
		Outcome: execdomain.Outcome{Status: execdomain.Completed}})
	plan := Plan{ShowFrom: 1, Resumed: true, LiveSeq: 4}
	got, err := run3(t, plan, followOf(cs, errNoEnd))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"1.2 TOOL_CALL_START", "1.3 TOOL_CALL_END", "1.4 TOOL_CALL_RESULT", " CUSTOM:" + ReplayEndName,
		"1.5 CUSTOM:" + runevent.ToolResultMetadataName, "1.6 RUN_FINISHED"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("frames %q, want %q", got, want)
	}
}

// A result held for its successor is not written when the follow fails or
// restarts before it: the client reconnects from the cursor before it and
// reads the result again with its metadata.
func TestHeldResultIsDroppedWhenTheFollowEnds(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		end  error
		want error
	}{
		{"on a read error", errors.New("read failed"), nil},
		{"on a restart", nil, errRestarted},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := run3(t, Fresh(), followOf(stored(t), c.end))
			if err == nil || (c.want != nil && !errors.Is(err, c.want)) || (c.want == nil && !errors.Is(err, c.end)) {
				t.Fatalf("streamRun = %v", err)
			}
			if want := "1.2 TOOL_CALL_START,1.3 TOOL_CALL_END"; strings.Join(got, ",") != want {
				t.Fatalf("frames %q, want %s and no result", got, want)
			}
		})
	}
}
