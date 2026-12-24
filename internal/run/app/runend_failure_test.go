package app_test

import (
	"encoding/json"
	"testing"
	"time"

	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/runevent"
)

func failed(kind runevent.FailureKind, reason string) execdomain.Outcome {
	o := rundomain.Failed(kind)
	o.Reason = reason
	return o
}

// Ports of TestRunFailurePreservesCategoryAfterPersistence and
// TestRunErrorEventStoredSubagentCapacity (03-business-tests-chat rows 10,
// 44, 58; main-0fe2cfe#5): a failed run's kind, text and finish reason are
// read back the same from its failure entry, its root execution and the
// seal a reconnect replays, so the RUN_ERROR shown then is byte-equal to
// the live one. An outcome without text, as a run given up on, shows the
// kind's FailureText.
func TestRunEndPersistsFailure(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name         string
		outcome      execdomain.Outcome
		kind         runevent.FailureKind
		text, finish string
	}{
		{"upstream", failed(runevent.FailureUnavailable, "503 overloaded"), runevent.FailureUnavailable, "503 overloaded", ""},
		{"truncated", failed(runevent.FailureOutputTruncated, "输出达到上限被截断"),
			runevent.FailureOutputTruncated, "输出达到上限被截断", "length"},
		{"internal", failed(runevent.FailureInternal, "服务端内部错误：dial tcp 10.0.0.1:5432: connection refused"),
			runevent.FailureInternal, "服务端内部错误：dial tcp 10.0.0.1:5432: connection refused", ""},
		{"no channel", failed(runevent.FailureNoModelChannel, "没有可用的模型渠道，请先在设置中添加"),
			runevent.FailureNoModelChannel, "没有可用的模型渠道，请先在设置中添加", ""},
		{"subagent capacity without text", rundomain.Failed(runevent.FailureSubagentCapacity), runevent.FailureSubagentCapacity,
			"too many sub-agents running in this conversation tree; wait for some to finish or do the task yourself", ""},
		{"given up without text", rundomain.Failed(runevent.FailureInternal), runevent.FailureInternal, "服务端内部错误", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			both(t, func(t *testing.T, d fx) {
				w, in := claimed(t, d, "1", time.Minute)
				round(t, d, &w)
				p := endPlan(t, d, w.Ref.Run, in.Lease, tt.outcome)
				p.FinishReason = tt.finish
				if err := d.Stores.EndRun(ctx, p); err != nil {
					t.Fatal(err)
				}
				var f *wire.Failure
				for _, e := range entries(t, d, w.Branch, w.Expected) {
					if e, ok := e.(wire.Failure); ok {
						f = &e
					}
				}
				if f == nil || f.Kind != tt.kind || f.Message != tt.text || f.FinishReason != tt.finish || f.Stop != nil {
					t.Fatalf("failure entry %+v", f)
				}
				want := execdomain.Outcome{Status: execdomain.Failed, FailureKind: tt.kind, Reason: tt.text}
				if got := execution(t, d, rootExec(t, d, w)).Outcome(); got != want {
					t.Fatalf("root outcome %+v, want %+v", got, want)
				}
				seal := sealOf(t, chunks(t, d, w))
				if seal != want {
					t.Fatalf("seal outcome %+v, want %+v", seal, want)
				}
				live, _ := json.Marshal(runevent.NewRunError(want.FailureKind, want.Reason))
				stored, _ := json.Marshal(runevent.NewRunError(seal.FailureKind, seal.Reason))
				if string(live) != string(stored) {
					t.Fatalf("RUN_ERROR live %s, stored %s", live, stored)
				}
			})
		})
	}
}

func sealOf(t *testing.T, cs []execdomain.Chunk) execdomain.Outcome {
	t.Helper()
	for _, c := range cs {
		if c.Kind == execdomain.ChunkSeal {
			return c.Outcome
		}
	}
	t.Fatal("no seal")
	return execdomain.Outcome{}
}
