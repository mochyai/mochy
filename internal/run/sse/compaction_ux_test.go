package sse_test

import (
	"context"
	"net/http"
	"testing"

	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	execdomain "github.com/mochyai/mochy/internal/execution/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/run/agui"
	rundomain "github.com/mochyai/mochy/internal/run/domain"
	"github.com/mochyai/mochy/internal/runevent"
	"github.com/mochyai/mochy/internal/store"
	workapp "github.com/mochyai/mochy/internal/work/app"
	workdomain "github.com/mochyai/mochy/internal/work/domain"
)

func (f *fixture) startCompactRun(t *testing.T, owner kernel.OwnerID, tree kernel.TreeID, branch kernel.BranchID, runID kernel.RunID, admitKey string) startedExec {
	t.Helper()
	ctx := context.Background()
	execID := kernel.ExecOf(runID)
	var itemID workdomain.ItemID
	err := f.db.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
		var werr error
		itemID, _, werr = f.work.EnqueueTx(ctx, tx, workapp.EnqueueReq{
			Kind: "test.run", Key: workdomain.DedupeKey(runID), Payload: []byte("{}"),
		})
		if werr != nil {
			return werr
		}
		row := execapp.RunRow{
			ID: execID, Owner: owner, Tree: tree, Branch: branch, Kind: string(rundomain.KindCompact),
			AdmitKey: admitKey, ConfigBody: nil, Mode: string(agentdomain.ModeAgent),
			Root: execID, RootBranch: branch, AdmittedAt: f.clk.Now(),
		}
		cmd := execapp.StartCmd{
			ID: execID, Kind: execdomain.KindRun, Delivery: execdomain.Foreground,
			Work: itemID, Owner: owner, Branch: branch, RootRun: runID,
		}
		_, err := f.exec.AdmitRunIn(ctx, f.exec.Unit(tx), row, cmd)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return f.openAttempt(t, runID, execID, kernel.WriterKey(branch), 1, "")
}

func TestRunStartedCarriesRunKindEvenWithoutConfig(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startCompactRun(t, "o1", "t1", "b1", "r1", "compact-1")
	f.emit(t, se, runevent.NewStepStarted("context_compaction"))
	f.emit(t, se, runevent.NewStepFinished("context_compaction"))
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	// Profile 2 carries runKind on RUN_STARTED.
	rec2 := f.getProfile(t, "/branches/b1/events", "o1", "")
	if rec2.Code != http.StatusOK {
		t.Fatalf("profile 2 status = %d %s", rec2.Code, rec2.Body.String())
	}
	frames2 := parseSSE(t, rec2.Body)
	if frames2[0].ev["runKind"] != string(rundomain.KindCompact) {
		t.Fatalf("profile 2 RUN_STARTED = %v, want runKind=compact", frames2[0].ev)
	}

	// Profile 3 carries mochy.runKind in RUN_STARTED metadata.
	events3 := f.read3(t, "/branches/b1/events?profile=3", "")
	started := events3[0].(agui.RunStarted)
	if started.Metadata["mochy.runKind"] != string(rundomain.KindCompact) {
		t.Fatalf("profile 3 RUN_STARTED metadata = %+v, want mochy.runKind=compact", started.Metadata)
	}
}

func TestProfile3MidCompactionFromRoundReplay(t *testing.T) {
	t.Parallel()
	mustCustom := func(t *testing.T, name string, v any) runevent.Event {
		t.Helper()
		ev, err := runevent.NewCustom(name, v)
		if err != nil {
			t.Fatal(err)
		}
		return ev
	}

	t.Run("before any round replays step and compaction_started", func(t *testing.T) {
		f := newFixture(t)
		se := f.startCompactRun(t, "o1", "t1", "b1", "r1", "compact-1")
		f.emit(t, se, runevent.NewStepStarted("context_compaction"))
		f.emit(t, se, mustCustom(t, runevent.CompactionStartedName, runevent.CompactionStarted{MessageID: 4, UID: "a2"}))
		f.emit(t, se, runevent.NewStepFinished("context_compaction"))
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

		events := f.read3(t, "/branches/b1/events?from=round&profile=3", "")
		var foundStep, foundStarted bool
		for _, e := range events {
			switch ev := e.(type) {
			case agui.StepStarted:
				if ev.StepName == "context_compaction" {
					foundStep = true
				}
			case agui.Custom:
				if ev.Name == "mochy."+runevent.CompactionStartedName {
					foundStarted = true
					m, _ := ev.Value.(map[string]any)
					if m["message_uid"] != "a2" {
						t.Fatalf("compaction_started value = %#v, want message_uid=a2", ev.Value)
					}
				}
			}
		}
		if !foundStep || !foundStarted {
			t.Fatalf("from=round replay missed compaction events: step=%v started=%v events=%v", foundStep, foundStarted, types(events))
		}
	})

	t.Run("after completed round replays step and compaction_started", func(t *testing.T) {
		f := newFixture(t)
		se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Planner")
		if _, err := f.exec.OpenRound(se.lease, 1, ""); err != nil {
			t.Fatal(err)
		}
		f.emit(t, se, runevent.NewTextMessageStart("m1"))
		f.emit(t, se, runevent.NewTextMessageContent("m1", "round 1"))
		f.emit(t, se, runevent.NewTextMessageEnd("m1"))
		f.cut(t, se)
		f.emit(t, se, runevent.NewStepStarted("context_compaction"))
		f.emit(t, se, mustCustom(t, runevent.CompactionStartedName, runevent.CompactionStarted{MessageID: 2, UID: "m1"}))
		f.emit(t, se, runevent.NewStepFinished("context_compaction"))
		f.cut(t, se)
		f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

		events := f.read3(t, "/branches/b1/events?from=round&profile=3", "")
		var foundStep, foundStarted bool
		for _, e := range events {
			switch ev := e.(type) {
			case agui.StepStarted:
				if ev.StepName == "context_compaction" {
					foundStep = true
				}
			case agui.Custom:
				if ev.Name == "mochy."+runevent.CompactionStartedName {
					foundStarted = true
					m, _ := ev.Value.(map[string]any)
					if m["message_uid"] != "m1" {
						t.Fatalf("compaction_started value = %#v, want message_uid=m1", ev.Value)
					}
				}
			}
		}
		if !foundStep || !foundStarted {
			t.Fatalf("from=round after round 1 missed compaction events: step=%v started=%v events=%v", foundStep, foundStarted, types(events))
		}
	})
}

func TestContextNoticeStreamProfiles(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	se := f.startRun(t, "o1", "t1", "b1", "r1", "admit-1", agentdomain.ModeAgent, "agent_1", "Planner")
	noticeEv, err := runevent.NewCustom(runevent.ContextNoticeName, runevent.ContextNotice{
		ID:        "ctx:b1:6",
		Kind:      runevent.ContextNoticeSkillUpdate,
		AfterNo:   3,
		CreatedAt: "2026-12-07T00:00:00Z",
		Skills:    &runevent.SkillChanges{Added: []string{"alpha"}, Removed: []string{"beta"}},
		Text:      "<system-reminder>\nSkills updated\n</system-reminder>",
	})
	if err != nil {
		t.Fatal(err)
	}
	f.emit(t, se, noticeEv)
	f.cut(t, se)
	f.endExec(t, se, execdomain.Outcome{Status: execdomain.Completed})

	// Profile 2 keeps unprefixed context_notice.
	rec2 := f.getProfile(t, "/branches/b1/events", "o1", "")
	if rec2.Code != http.StatusOK {
		t.Fatalf("profile 2 status = %d", rec2.Code)
	}
	frames2 := parseSSE(t, rec2.Body)
	if len(frames2) < 2 || frames2[1].ev["name"] != runevent.ContextNoticeName {
		t.Fatalf("profile 2 frame[1] = %v, want context_notice", frames2[1].ev)
	}

	// Profile 3 emits mochy.context_notice with intact payload.
	events3 := f.read3(t, "/branches/b1/events?profile=3", "")
	var found bool
	for _, e := range events3 {
		if c, ok := e.(agui.Custom); ok && c.Name == "mochy."+runevent.ContextNoticeName {
			found = true
			m, _ := c.Value.(map[string]any)
			if m["id"] != "ctx:b1:6" || m["kind"] != runevent.ContextNoticeSkillUpdate ||
				m["text"] != "<system-reminder>\nSkills updated\n</system-reminder>" {
				t.Fatalf("profile 3 context_notice value = %#v", c.Value)
			}
		}
	}
	if !found {
		t.Fatalf("missing mochy.context_notice in %v", types(events3))
	}
}
