package loop_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convapp "github.com/mochyai/mochy/internal/conversation/app"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	app "github.com/mochyai/mochy/internal/run/app/loop"
	domain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
)

// fixture is the old compactionFixture: a goal, a round of two calls whose
// results finished out of order, a reply, a user turn and the latest
// reply. The run's own request after it is refused, so compaction keeps
// the latest reply.
var fixture = []string{
	"u:Goal: repair upload cancellation. Do not change the public API.",
	"a:+test-unit+test-network",
	"t:test-network:Network test failed; cancellation still pending.",
	"t:test-unit:Unit tests pass.",
	"a:Only unit tests pass; real network validation remains.",
	"u:Inspect proxy handling next. Keep the public API unchanged.",
	"a:Found proxy cancellation propagation missing; not yet fixed.",
}

// fixturePrefix is what a summary of the whole fixture before its latest
// reply shows: the results in call order (unit first).
var fixturePrefix = []string{
	"Goal: repair upload cancellation. Do not change the public API.", "",
	"Unit tests pass.", "Network test failed; cancellation still pending.",
	"Only unit tests pass; real network validation remains.",
	"Inspect proxy handling next. Keep the public API unchanged.",
}

// refusing is the fixture's run: its first request is refused, its
// summary requests are answered by summarize, the n-th with n, and the
// retried request is answered "done".
func refusing(t *testing.T, summarize func(n int, in []*schema.Message) turn) (*harness, *windowModel) {
	h := newMemHarness(t)
	seedPath(h, fixture...)
	m := &windowModel{window: 1 << 20, replies: []turn{{err: overflow()}}, summarize: summarize}
	var purposes []string
	windowed(h, m, nil, &purposes)
	return h, m
}

func segmentOf(t *testing.T, h *harness) (string, bool) {
	t.Helper()
	hist, err := h.mem.d.Stores.Conversation.ReadMessages(t.Context(), "b1")
	if err != nil {
		t.Fatal(err)
	}
	if hist.Segment == nil {
		return "", false
	}
	return hist.Segment.Summary, true
}

func sizes(reqs [][]*schema.Message) string {
	var out []int
	for _, in := range reqs {
		out = append(out, len(contents(in)))
	}
	return fmt.Sprint(out)
}

// Old TestCompactionRepeatedAndRestored (its first half) and
// TestCompactionInterruptedRound: the summary request shows the path
// before the latest reply as the run's request would, results in call
// order; the latest reply stays raw.
func TestCompactionSummarizesBeforeTheLatestReply(t *testing.T) {
	t.Parallel()
	var got []string
	h, _ := refusing(t, func(_ int, in []*schema.Message) turn {
		got = contents(in)
		return turn{text: "Summary 1", stop: "stop"}
	})
	h.mustDrive(app.Ended)
	if fmt.Sprint(got) != fmt.Sprint(fixturePrefix) {
		t.Fatalf("summary prefix %q", got)
	}
	if s, ok := segmentOf(t, h); !ok || s != "Summary 1" {
		t.Fatalf("segment %q", s)
	}
}

// Old TestCompactionBacksOffWhenSummaryOverflows: a summary request that
// itself overflows retries one completed request earlier, committing a
// segment of that prefix, and the next summary merges it with what came
// after; the last segment ends before the kept reply.
func TestCompactionBacksOffWhenSummaryOverflows(t *testing.T) {
	t.Parallel()
	t.Run("segmented", func(t *testing.T) {
		t.Parallel()
		var reqs [][]*schema.Message
		h, _ := refusing(t, func(n int, in []*schema.Message) turn {
			reqs = append(reqs, in)
			if n == 1 {
				return turn{err: overflow()}
			}
			return turn{text: fmt.Sprint("Summary ", n), stop: "stop"}
		})
		if res := h.mustDrive(app.Ended); res.Outcome.Kind != domain.OutcomeDone {
			t.Fatalf("outcome %+v", res.Outcome)
		}
		if sizes(reqs) != "[6 4 3]" || contents(reqs[2])[0] != domain.Handoff("Summary 2") ||
			contents(reqs[2])[1] != fixturePrefix[4] {
			t.Fatalf("sizes %s, merge %q", sizes(reqs), contents(reqs[2]))
		}
		if s, _ := segmentOf(t, h); s != "Summary 3" || strings.Count(steps(h), "start@") != 1 {
			t.Fatalf("segment %q, steps %s", s, steps(h))
		}
	})
	t.Run("merge overflows", func(t *testing.T) {
		t.Parallel()
		h, _ := refusing(t, func(n int, _ []*schema.Message) turn {
			if n == 2 {
				return turn{text: "Summary", stop: "stop"}
			}
			return turn{err: overflow()}
		})
		res := h.mustDrive(app.Ended)
		want := "compact context: invalid compaction boundary: no completed request to summarize (summary request: " + overflowText + ")"
		if o := res.Outcome; o.Failure != runevent.FailureContextOverflow || o.Reason != want {
			t.Fatalf("outcome %+v", o)
		}
	})
	t.Run("exhausted", func(t *testing.T) {
		t.Parallel()
		var reqs [][]*schema.Message
		h, _ := refusing(t, func(_ int, in []*schema.Message) turn {
			reqs = append(reqs, in)
			return turn{err: overflow()}
		})
		res := h.mustDrive(app.Ended)
		want := "compact context: invalid compaction boundary: no completed request to summarize (summary request: " + overflowText + ")"
		if _, ok := segmentOf(t, h); ok || sizes(reqs) != "[6 4 1]" || res.Outcome.Failure != runevent.FailureContextOverflow ||
			res.Outcome.Reason != want {
			t.Fatalf("sizes %s, outcome %+v", sizes(reqs), res.Outcome)
		}
	})
}

// Old TestCompactionRejectsInvalidAndFailedWork: whatever fails a
// compaction (an empty summary, a model error, a cancelled ctx, a write
// since the summary was planned, a database error) writes no segment and
// keeps the request's context; the summary is asked for once.
func TestCompactionLeavesNoTrace(t *testing.T) {
	t.Parallel()
	for _, c := range []string{"empty", "model-error", "canceled", "new-message", "new-compaction", "database-error"} {
		t.Run(c, func(t *testing.T) {
			t.Parallel()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			failTx := false
			calls := 0
			var h *harness
			h, _ = refusing(t, func(_ int, _ []*schema.Message) turn {
				calls++
				switch c {
				case "empty":
					return turn{text: " ", stop: "stop"}
				case "model-error":
					return turn{err: &modelapp.CallError{Class: modeldomain.FailUnavailable, Err: errors.New("model unavailable")}}
				case "canceled":
					cancel()
				case "new-message":
					h.mem.Seed(msg.Node{ID: "late", Meta: msg.NodeMeta{Kind: wire.RoleUser}, Msg: schema.UserMessage("New requirement")})
				case "new-compaction":
					h.mem.tx(func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
						v, err := h.mem.conv(l).Branches().WriteView(ctx, "b1")
						if err != nil {
							return err
						}
						lease := h.mem.lease
						path, err := convapp.NewFoldBranch(h.mem.conv(l).Branches()).Do(ctx, "b1")
						if err != nil {
							return err
						}
						_, _, err = convapp.AppendSegment(ctx, h.mem.conv(l), "b1", v.Head, &lease, wire.Segment{UpTo: refOf(path.Entries, "s5"), Summary: "Winning summary"}, "s6")
						return err
					})
				case "database-error":
					failTx = true
				}
				return turn{text: "Candidate summary", stop: "stop"}
			})
			h.db = hookTx(func(int) error {
				if failTx {
					return errors.New("database refused the write")
				}
				return nil
			})
			res, err := h.drive(ctx, false)
			if calls != 1 {
				t.Fatalf("summary asked for %d times", calls)
			}
			s, ok := segmentOf(t, h)
			if c == "new-compaction" {
				if s != "Winning summary" {
					t.Fatalf("winning summary overwritten: %q", s)
				}
			} else if ok {
				t.Fatalf("failed work wrote segment %q", s)
			}
			// A summary model failure ends the run with its own kind, an
			// empty summary as the old upstream error; the others hand the
			// attempt back.
			if want := map[string]runevent.FailureKind{"empty": runevent.FailureContextOverflow, "model-error": runevent.FailureUnavailable}[c]; want != "" {
				if err != nil || res.Outcome.Failure != want {
					t.Fatalf("outcome %+v, %v", res.Outcome, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("drive ended without an error")
			}
			if (c == "new-message" || c == "new-compaction") && !errors.Is(err, app.ErrSeqConflict) {
				t.Fatalf("err %v, want a seq conflict", err)
			}
		})
	}
}

// Old TestAutoCompactionSummaryReply: a summary reply that calls a tool,
// is empty or is cut short fails the run, writing nothing, with the old
// system's kind and text: an upstream error naming the compaction, or the
// cut round's own text.
func TestCompactionSummaryReply(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name   string
		reply  turn
		kind   runevent.FailureKind
		reason string
	}{
		{"tool call", turn{calls: []schema.ToolCall{call("s1", "bulk", `{}`)}}, runevent.FailureContextOverflow, "compact context: summary request called a tool"},
		{"empty", turn{text: "<analysis>notes</analysis>", stop: "stop"}, runevent.FailureContextOverflow, "compact context: summary is empty"},
		{"truncated", turn{text: "<summary>partial", stop: "length"}, runevent.FailureOutputTruncated, "输出达到上限被截断"},
		{"filtered", turn{text: "<summary>partial", stop: "content_filter"}, runevent.FailureContentFiltered, "输出被提前终止（content_filter）"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			h, _ := refusing(t, func(int, []*schema.Message) turn { return c.reply })
			res := h.mustDrive(app.Ended)
			if o := res.Outcome; o.Failure != c.kind || o.Reason != c.reason {
				t.Fatalf("outcome %+v", o)
			}
			if _, ok := segmentOf(t, h); ok || len(h.mem.Nodes()) != len(fixture) {
				t.Fatalf("failed compaction wrote %v", h.roles())
			}
		})
	}
}

// Old TestCompactionRepeatedAndRestored (its second half): a new attempt
// after a crash rebuilds the compacted request from history alone, the
// one the crashed attempt would have sent, and judges a refusal of it as
// the crashed one would: still too long after compaction.
func TestCompactionSurvivesACrash(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancelCause(context.Background())
	h, m := refusing(t, func(int, []*schema.Message) turn { return turn{text: "Summary", stop: "stop"} })
	m.replies = append(m.replies, turn{hook: func() { cancel(errGiveUp) }, err: errInfra})
	if _, err := h.drive(ctx, false); !errors.Is(err, errGiveUp) {
		t.Fatalf("first attempt: %v", err)
	}
	reqs := m.requests()
	want, _ := json.Marshal(withoutEinoIDs(reqs[len(reqs)-1]))
	m.replies = []turn{{err: overflow()}}
	res := h.mustDrive(app.Ended)
	reqs = m.requests()
	got, _ := json.Marshal(withoutEinoIDs(reqs[len(reqs)-1]))
	if string(got) != string(want) {
		t.Fatalf("rebuilt request\n  %s\nwant\n  %s", got, want)
	}
	if o := res.Outcome; o.Failure != runevent.FailureContextOverflow || !strings.HasPrefix(o.Reason, domain.TextStillOverflowing) {
		t.Fatalf("outcome %+v", o)
	}
	if s, _ := segmentOf(t, h); s != "Summary" || len(h.mem.Nodes()) != len(fixture) {
		t.Fatalf("segment %q, raw %v", s, h.roles())
	}
}
