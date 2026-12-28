//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/blob/blobtest/s3server"
	"github.com/mochyai/mochy/internal/identity/oidc/oidctest"
	memorydomain "github.com/mochyai/mochy/internal/memory/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/fakeoai"
)

// PrevServerEnv names a server binary built from the previous release;
// scripts/rollback-check.sh builds one and sets it.
const PrevServerEnv = "MOCHY_PREV_SERVER"

// TicketServerEnv names the last release before the login rewrite, the
// one that still exchanged identity tickets and read the profile's
// authority and avatar columns; scripts/rollback-check.sh builds it from
// the commit that removed app/ticket.go and sets it.
const TicketServerEnv = "MOCHY_TICKET_SERVER"

// TestRollbackCompat: a release that fails its readiness gate is rolled
// back to the previous image after its migrations already ran, so the
// previous binary must still serve the database this build migrated. The
// previous release writes a conversation; this build migrates the
// database and continues it; the previous release, started again, reads
// both turns, continues the branch and starts a new tree. Migrations
// therefore only expand: what the previous release still reads or writes
// is dropped one release later. Each release also pairs a computer the
// others must list: machine rows are read with their connection state.
func TestRollbackCompat(t *testing.T) {
	prev := os.Getenv(PrevServerEnv)
	if prev == "" {
		t.Skip(PrevServerEnv + " is not set; scripts/rollback-check.sh builds the previous release and sets it")
	}
	dsn := pgEngine.dsn(t)
	up := fakeoai.New(t, fakeoai.Text("one"), fakeoai.Text("two"), fakeoai.Text("three"), fakeoai.Text("four"))
	dir := t.TempDir()
	machines := machinesConfig(t, 120)

	old := startServerBin(t, prev, "previous", dsn, filepath.Join(dir, "previous"), machines...)
	old.preAPI = isPreAPI(old)
	preset := old.configure(up)
	first := old.newTree(preset, "hi")
	requireReply(t, old.follow(first, "").toEnd(t), "one")
	oldPC := pairComputer(t, old)
	old.terminate()

	cur := startServer(t, "current", dsn, filepath.Join(dir, "current"), machines...)
	if got := texts(cur.history(first.Branch)); got != "hi|one" {
		t.Fatalf("this build reads the previous release's history as %q", got)
	}
	requireReply(t, cur.follow(cur.send(first.Branch, preset, "again"), "").toEnd(t), "two")
	curPC := pairComputer(t, cur)
	if got := machineIDs(cur); !slices.Contains(got, oldPC.id) || !slices.Contains(got, curPC.id) {
		t.Fatalf("this build lists the machines %v, want %s and %s", got, oldPC.id, curPC.id)
	}

	// Dedicated upstream & preset for salvage rollback scenarios so up's
	// [one, two, three, four] queue stays strictly aligned with first/tree.
	const todoArgs = `{"todos":[{"id":"1","content":"check","status":"completed"}]}`
	salvageUp := fakeoai.New(t,
		// 1) Completed salvage dual-node [M2, M1] + final reply on cur.
		fakeoai.Reply{
			Content: []string{"kept"},
			ToolCalls: []fakeoai.ToolCall{
				{ID: "call_ok", Name: "update_plan", Arguments: todoArgs},
				{ID: "call_cut", Name: "update_plan", Arguments: `{"todos":[`},
			},
			FinishReason: "length",
		},
		fakeoai.Text("after-salvage"),
		// 2) Open Keep parked on AskUserQuestion when cur stops (old binary takes over).
		fakeoai.Reply{
			Content: []string{"kept-open"},
			ToolCalls: []fakeoai.ToolCall{
				{ID: "call_ask_open", Name: "AskUserQuestion", Arguments: askArgs},
				{ID: "call_cut_open", Name: "update_plan", Arguments: `{"todos":[`},
			},
			FinishReason: "length",
		},
		// 3) Interrupted salvage whose channel exhausts immediately on a mid-stream
		//    quota error (persisting RouteState.Stopped) while AskUserQuestion parks;
		//    old binary takes over after rollback.
		fakeoai.Reply{
			Content: []string{"kept-stop"},
			ToolCalls: []fakeoai.ToolCall{
				{ID: "call_ask_stop", Name: "AskUserQuestion", Arguments: askArgs},
				{ID: "call_cut_stop", Name: "update_plan", ArgPieces: []string{`{"todos":[`, `]}`}},
			},
			Inject:       `{"error":{"type":"insufficient_quota","message":"quota exceeded"}}`,
			InjectBefore: 4,
			CutAfter:     4,
		},
	)
	salvagePreset := cur.configureAt(salvageUp, "e2e-salvage", "todo", "interaction")

	salvagedDone := cur.newTree(salvagePreset, "run-salvage")
	cur.follow(salvagedDone, "").requireSuccess(t)
	if got := texts(cur.history(salvagedDone.Branch)); !strings.Contains(got, "kept") || !strings.Contains(got, "after-salvage") {
		t.Fatalf("this build salvaged history = %q, want kept and after-salvage", got)
	}

	waitPendingAsk := func(branch string) {
		t.Helper()
		var pending struct {
			Questions []askStatus `json:"questions"`
		}
		eventually(t, "pending question on "+branch, func() bool {
			cur.call(http.MethodGet, "/api/branches/"+branch+"/questions", nil, http.StatusOK, &pending)
			return len(pending.Questions) == 1
		})
	}

	salvagedOpen := cur.newTree(salvagePreset, "run-salvage-open")
	openSt := cur.follow(salvagedOpen, "")
	openSt.until(t, func(e event) bool { return e.Type == "CUSTOM" && e.Name == "ask_user_question" })
	waitPendingAsk(salvagedOpen.Branch)

	salvagedStop := cur.newTree(salvagePreset, "run-salvage-stop")
	stopSt := cur.follow(salvagedStop, "")
	stopSt.until(t, func(e event) bool { return e.Type == "CUSTOM" && e.Name == "ask_user_question" })
	waitPendingAsk(salvagedStop.Branch)

	// Dedicated upstream & presets for native context_epoch / context_delta
	// rollback scenarios (native epoch + delta, compaction UpTo native delta,
	// and delegate fork:true at native LastClosed).
	const (
		rbInstrA = "rollback native instructions A"
		rbInstrB = "rollback native instructions B"
	)
	wantHashA := wire.InstructionsHash(rbInstrA)
	wantHashB := wire.InstructionsHash(rbInstrB)
	ctxUp := fakeoai.New(t,
		// 1) Native epoch + native delta branch on cur.
		fakeoai.Text("native-1"),
		fakeoai.Text("native-2"),
		// 2) Compaction whose Segment.UpTo lands on a native context_delta entry.
		fakeoai.Text("compact-1"),
		fakeoai.Text("compact-2"),
		fakeoai.Fail(400, "This model's maximum context length is 4096 tokens"),
		fakeoai.Text("Summary covering native delta."),
		fakeoai.Text("compact-3-ok"),
		// 3) Delegate fork:true whose parent LastClosed is a native context_epoch.
		fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{
			ID:        "rb_fork",
			Name:      "Agent",
			Arguments: `{"description":"Rollback fork","prompt":"do rollback fork","fork":true}`,
		}}},
		fakeoai.Text("fork-child-done"),
		fakeoai.Text("fork-parent-done"),
	)
	ctxModel := configureModel(cur.client, ctxUp, "rollback-ctx")
	ctxPresetA, _ := createPreset(cur.client, "rb-ctx-a", ctxModel, "CtxA", "", rbInstrA, "agent", []string{"agent", "web"}, nil)
	ctxPresetB, _ := createPreset(cur.client, "rb-ctx-b", ctxModel, "CtxB", "", rbInstrB, "chat", nil, nil)

	nativeCtx := cur.newTree(ctxPresetA, "native turn 1")
	cur.follow(nativeCtx, "").requireSuccess(t)
	cur.follow(cur.send(nativeCtx.Branch, ctxPresetB, "native turn 2"), "").requireSuccess(t)
	checkNativeEpochAndDelta(t, cur.client, nativeCtx.Branch, wantHashB, true)
	nativeMsgsBefore := branchMessages(t, cur.client, nativeCtx.Branch, wantHashB)

	compactCtx := cur.newTree(ctxPresetA, "compact turn 1")
	cur.follow(compactCtx, "").requireSuccess(t)
	cur.follow(cur.send(compactCtx.Branch, ctxPresetB, "compact turn 2"), "").requireSuccess(t)
	cur.follow(cur.send(compactCtx.Branch, ctxPresetB, "compact turn 3"), "").requireSuccess(t)
	compactDeltaRef := checkCompactionUpToNativeDelta(t, cur.client, compactCtx.Branch, wantHashB)
	compactMsgsBefore := branchMessages(t, cur.client, compactCtx.Branch, wantHashB)
	if compactMsgsBefore.ContextStart == nil || compactMsgsBefore.ContextStart.No == 0 {
		t.Fatalf("compacted branch /messages missing context_start: %+v", compactMsgsBefore)
	}

	forkParent := cur.newTree(ctxPresetA, "fork parent turn 1")
	cur.follow(forkParent, "").requireSuccess(t)
	forkParentEpochRef, forkChildBranch := checkDelegateForkAtNativeEpoch(t, cur.client, forkParent.Tree, forkParent.Branch, wantHashA)
	forkParentMsgsBefore := branchMessages(t, cur.client, forkParent.Branch, wantHashA)
	forkChildMsgsBefore := branchMessages(t, cur.client, forkChildBranch, wantHashA)
	cur.terminate()

	back := startServerBin(t, prev, "rolled back", dsn, filepath.Join(dir, "back"), machines...)
	back.preAPI = isPreAPI(back)
	if got := texts(back.history(first.Branch)); got != "hi|one|again|two" {
		t.Fatalf("after the rollback the history reads %q", got)
	}
	if got := machineIDs(back); !slices.Contains(got, oldPC.id) || !slices.Contains(got, curPC.id) {
		t.Fatalf("after the rollback the machines read %v, want %s and %s", got, oldPC.id, curPC.id)
	}
	requireReply(t, back.follow(back.send(first.Branch, preset, "back"), "").toEnd(t), "three")
	if got := texts(back.history(first.Branch)); got != "hi|one|again|two|back|three" {
		t.Fatalf("after the rollback's turn the history reads %q", got)
	}
	tree := back.newTree(preset, "new")
	requireReply(t, back.follow(tree, "").toEnd(t), "four")
	if got := texts(back.history(tree.Branch)); got != "new|four" {
		t.Fatalf("a tree started after the rollback reads %q", got)
	}

	answerAsk := func(t *testing.T, branch, callID string) {
		t.Helper()
		q := waitPendingQuestion(t, back, branch)
		if q.ToolCallID != callID {
			t.Fatalf("pending question on %s = %+v, want call %s", branch, q, callID)
		}
		var got struct {
			Outcome struct {
				Kind string `json:"kind"`
			} `json:"outcome"`
		}
		back.call(http.MethodPost, "/api/questions/"+q.ID+"/answer", answerOf("Postgres", "Auth"), http.StatusOK, &got)
		if got.Outcome.Kind != "answered" {
			t.Fatalf("answer %s = %+v", callID, got)
		}
	}

	t.Run("salvage_dual_node_compat", func(t *testing.T) {
		salvageUp.Enqueue(fakeoai.Text("rollback-continued"))
		got := texts(back.history(salvagedDone.Branch))
		if !strings.Contains(got, "kept") || !strings.Contains(got, "after-salvage") {
			t.Fatalf("after rollback salvaged branch history = %q, want kept and after-salvage", got)
		}
		back.follow(back.send(salvagedDone.Branch, salvagePreset, "post-rollback"), "").requireSuccess(t)
		gotAfter := texts(back.history(salvagedDone.Branch))
		if !strings.Contains(gotAfter, "post-rollback") || !strings.Contains(gotAfter, "rollback-continued") {
			t.Fatalf("after rollback continuation history = %q, want post-rollback and rollback-continued", gotAfter)
		}
	})

	t.Run("salvage_open_keep_takeover", func(t *testing.T) {
		salvageUp.Enqueue(fakeoai.Text("old-took-over"))
		if got := texts(back.history(salvagedOpen.Branch)); !strings.Contains(got, "kept-open") {
			t.Fatalf("after rollback open-Keep history = %q, want kept-open", got)
		}
		st := back.follow(salvagedOpen, "")
		answerAsk(t, salvagedOpen.Branch, "call_ask_open")
		st.requireSuccess(t)
		if got := texts(back.history(salvagedOpen.Branch)); !strings.Contains(got, "kept-open") || !strings.Contains(got, "old-took-over") {
			t.Fatalf("after rollback open-Keep takeover history = %q", got)
		}
	})

	t.Run("salvage_deferred_stop_rollback", func(t *testing.T) {
		salvageUp.Enqueue(fakeoai.Text("rollback-stop-resumed"))
		st := back.follow(salvagedStop, "")
		answerAsk(t, salvagedStop.Branch, "call_ask_stop")
		st.requireSuccess(t)
		if got := texts(back.history(salvagedStop.Branch)); !strings.Contains(got, "kept-stop") || !strings.Contains(got, "rollback-stop-resumed") {
			t.Fatalf("after rollback deferred-stop takeover history = %q", got)
		}
	})

	t.Run("native_epoch_and_delta_compat", func(t *testing.T) {
		checkNativeEpochAndDelta(t, back.client, nativeCtx.Branch, wantHashB, false)
		if got := branchMessages(t, back.client, nativeCtx.Branch, wantHashB); !reflect.DeepEqual(got, nativeMsgsBefore) {
			t.Fatalf("after rollback /messages = %+v, want %+v", got, nativeMsgsBefore)
		}
		if got := texts(back.history(nativeCtx.Branch)); got != "native turn 1|native-1|native turn 2|native-2" {
			t.Fatalf("after rollback native epoch+delta visible history = %q", got)
		}
		before := len(ctxUp.ChatRequests())
		ctxUp.Enqueue(fakeoai.Text("back-native-3"))
		back.follow(back.send(nativeCtx.Branch, ctxPresetB, "native turn 3"), "").requireSuccess(t)
		reqs := ctxUp.ChatRequests()[before:]
		if len(reqs) != 1 {
			t.Fatalf("native epoch+delta continuation requests = %d, want 1", len(reqs))
		}
		if gotSys := wireSystemText(t, reqs[0].Body); gotSys != rbInstrB {
			t.Fatalf("native epoch+delta continuation system = %q, want %q", gotSys, rbInstrB)
		}
		if bodyText := wireMessagesText(t, reqs[0].Body); !strings.Contains(bodyText, "native turn 1") ||
			!strings.Contains(bodyText, "native-2") || !strings.Contains(bodyText, "native turn 3") {
			t.Fatalf("native epoch+delta continuation missing expected messages: %s", bodyText)
		}
		if got := texts(back.history(nativeCtx.Branch)); got != "native turn 1|native-1|native turn 2|native-2|native turn 3|back-native-3" {
			t.Fatalf("after rollback native epoch+delta continuation = %q", got)
		}
		if got := sessionInstructionsHash(t, back.client, nativeCtx.Branch); got != wantHashB {
			t.Fatalf("after rollback continuation session instructions_hash = %q, want %q", got, wantHashB)
		}
		afterMsgs := branchMessages(t, back.client, nativeCtx.Branch, wantHashB)
		if len(afterMsgs.Messages) != len(nativeMsgsBefore.Messages)+2 {
			t.Fatalf("after continuation /messages count = %d, want %d", len(afterMsgs.Messages), len(nativeMsgsBefore.Messages)+2)
		}
	})

	t.Run("native_compaction_upto_compat", func(t *testing.T) {
		gotRef := checkCompactionUpToNativeDelta(t, back.client, compactCtx.Branch, wantHashB)
		if gotRef != compactDeltaRef {
			t.Fatalf("after rollback segment UpTo ref = %+v, want %+v", gotRef, compactDeltaRef)
		}
		if got := branchMessages(t, back.client, compactCtx.Branch, wantHashB); !reflect.DeepEqual(got, compactMsgsBefore) {
			t.Fatalf("after rollback compacted /messages = %+v, want %+v", got, compactMsgsBefore)
		}
		before := len(ctxUp.ChatRequests())
		ctxUp.Enqueue(fakeoai.Text("back-compact-4"))
		back.follow(back.send(compactCtx.Branch, ctxPresetB, "compact turn 4"), "").requireSuccess(t)
		reqs := ctxUp.ChatRequests()[before:]
		if len(reqs) != 1 {
			t.Fatalf("compacted continuation requests = %d, want 1", len(reqs))
		}
		if gotSys := wireSystemText(t, reqs[0].Body); gotSys != rbInstrB {
			t.Fatalf("compacted continuation system = %q, want %q", gotSys, rbInstrB)
		}
		msgText := wireMessagesText(t, reqs[0].Body)
		for _, want := range []string{"Summary covering native delta.", "compact-2", "compact turn 3", "compact-3-ok", "compact turn 4"} {
			if !strings.Contains(msgText, want) {
				t.Fatalf("compacted continuation missing %q: %s", want, msgText)
			}
		}
		for _, hidden := range []string{"compact turn 1", "compact-1", "compact turn 2"} {
			if strings.Contains(msgText, hidden) {
				t.Fatalf("compacted continuation leaked pre-compaction prefix %q: %s", hidden, msgText)
			}
		}
		if got := texts(back.history(compactCtx.Branch)); !strings.Contains(got, "compact-3-ok|compact turn 4|back-compact-4") {
			t.Fatalf("after rollback compacted continuation history = %q", got)
		}
	})

	t.Run("native_delegate_fork_compat", func(t *testing.T) {
		gotEpochRef, gotChild := checkDelegateForkAtNativeEpoch(t, back.client, forkParent.Tree, forkParent.Branch, wantHashA)
		if gotEpochRef != forkParentEpochRef || gotChild != forkChildBranch {
			t.Fatalf("after rollback delegate fork = (%+v, %s), want (%+v, %s)", gotEpochRef, gotChild, forkParentEpochRef, forkChildBranch)
		}
		if got := branchMessages(t, back.client, forkParent.Branch, wantHashA); !reflect.DeepEqual(got, forkParentMsgsBefore) {
			t.Fatalf("after rollback fork parent /messages = %+v, want %+v", got, forkParentMsgsBefore)
		}
		if got := branchMessages(t, back.client, forkChildBranch, wantHashA); !reflect.DeepEqual(got, forkChildMsgsBefore) {
			t.Fatalf("after rollback fork child /messages = %+v, want %+v", got, forkChildMsgsBefore)
		}
		beforeParent := len(ctxUp.ChatRequests())
		ctxUp.Enqueue(fakeoai.Text("back-fork-parent-2"))
		back.follow(back.send(forkParent.Branch, ctxPresetA, "parent follow-up"), "").requireSuccess(t)
		parentReqs := ctxUp.ChatRequests()[beforeParent:]
		if len(parentReqs) != 1 {
			t.Fatalf("fork parent continuation requests = %d, want 1", len(parentReqs))
		}
		if gotSys := wireSystemText(t, parentReqs[0].Body); gotSys != rbInstrA {
			t.Fatalf("fork parent continuation system = %q, want %q", gotSys, rbInstrA)
		}
		if got := texts(back.history(forkParent.Branch)); !strings.Contains(got, "parent follow-up|back-fork-parent-2") {
			t.Fatalf("after rollback fork parent continuation = %q", got)
		}
		beforeChild := len(ctxUp.ChatRequests())
		ctxUp.Enqueue(fakeoai.Text("back-fork-child-2"), fakeoai.Text("back-fork-parent-notified"))
		back.follow(back.send(forkChildBranch, ctxPresetA, "child follow-up"), "").requireSuccess(t)
		eventually(t, "fork parent notified and idle after child continuation", func() bool {
			return strings.Contains(texts(back.history(forkParent.Branch)), "back-fork-parent-notified") &&
				back.activity()[forkParent.Branch].idleWith("succeeded")
		})
		childReqs := ctxUp.ChatRequests()[beforeChild:]
		if len(childReqs) < 2 {
			t.Fatalf("fork child continuation + parent wake requests = %d, want >= 2", len(childReqs))
		}
		if gotSys := wireSystemText(t, childReqs[0].Body); gotSys != rbInstrA {
			t.Fatalf("fork child continuation system = %q, want %q", gotSys, rbInstrA)
		}
		if childBody := wireMessagesText(t, childReqs[0].Body); !strings.Contains(childBody, "fork parent turn 1") ||
			!strings.Contains(childBody, "child follow-up") {
			t.Fatalf("fork child continuation missing inherited turn or prompt: %s", childBody)
		}
		if got := texts(back.history(forkChildBranch)); !strings.Contains(got, "child follow-up|back-fork-child-2") {
			t.Fatalf("after rollback fork child continuation = %q", got)
		}
	})
	back.terminate()

	t.Run("memory_file_first_compat", func(t *testing.T) {
		memDSN := pgEngine.dsn(t)
		memDir := t.TempDir()
		conf := filepath.Join(memDir, "deploy.yaml")
		if err := os.WriteFile(conf, []byte("memories:\n  enabled: true\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		blobs := s3server.Start(t)
		blobs.Bucket(t, "memory")
		opts := []string{"-conf", conf, "--blob-url", blobs.URL("memory", "mochy/")}

		memFact := "rollback-memory-fact-42"
		cardRaw, err := memorydomain.FormatCard(memorydomain.Card{
			ID: "c-rb", Title: "RollbackFact", Summary: memFact,
			Origin: memorydomain.OriginBackground, UpdatedAt: time.Now().UTC(), Body: memFact,
		})
		if err != nil {
			t.Fatal(err)
		}
		card2Raw, err := memorydomain.FormatCard(memorydomain.Card{
			ID: "c-rb-2", Title: "RollbackFact2", Summary: "rollback-memory-fact-secondary",
			Origin: memorydomain.OriginBackground, UpdatedAt: time.Now().UTC(), Body: "secondary card body",
		})
		if err != nil {
			t.Fatal(err)
		}
		cardPath := "space:/" + memorydomain.CloudRoot + "/" + memorydomain.GlobalCardsPrefix + "rb_card.md"
		copyPath := "space:/" + memorydomain.CloudRoot + "/" + memorydomain.GlobalCardsPrefix + "rb_copy.md"
		writeArgs, err := json.Marshal(map[string]string{"file_path": cardPath, "content": string(cardRaw)})
		if err != nil {
			t.Fatal(err)
		}
		write2Args, err := json.Marshal(map[string]string{"file_path": copyPath, "content": string(card2Raw)})
		if err != nil {
			t.Fatal(err)
		}
		memUp := fakeoai.New(t,
			fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "w1", Name: "Write", Arguments: string(writeArgs)}}},
			fakeoai.Reply{ToolCalls: []fakeoai.ToolCall{{ID: "w2", Name: "Write", Arguments: string(write2Args)}}},
			fakeoai.Text("saved-and-copied"),
			fakeoai.Text("baked-old-memory"),
			fakeoai.Text("back-continued"),
			fakeoai.Text("back-new-tree"),
			fakeoai.Text("reupgraded-rebaked"),
		)
		memCur := startServer(t, "mem-current", memDSN, filepath.Join(memDir, "cur"), opts...)
		memModel := configureModel(memCur.client, memUp, "mem-rb")
		memPreset, _ := createPreset(memCur.client, "rb-mem", memModel, "MemRB", "", "Be brief.", "agent", []string{"fs"}, nil)
		// Route background maintenance to a held fake upstream so it never consumes memUp's replies.
		hold := fakeoai.NewGate()
		defer hold.Release()
		maintUp := fakeoai.New(t, fakeoai.Reply{Hold: hold})
		maintModel := configureModel(memCur.client, maintUp, "mem-rb-maint")
		memCur.call(http.MethodPut, "/api/memory/settings", map[string]any{"enabled": true, "model": maintModel}, http.StatusOK, nil)

		writerTree := memCur.newTree(memPreset, "seed memory")
		memCur.follow(writerTree, "").requireSuccess(t)
		eventually(t, "memory summary and cards ready", func() bool {
			var status struct {
				Ready bool `json:"ready"`
				Cards int  `json:"max_thread_count"`
			}
			memCur.call(http.MethodGet, "/api/memory/readiness?min_consolidated_threads=1", nil, http.StatusOK, &status)
			return status.Ready && status.Cards == 2
		})

		oldSess := memCur.newTree(memPreset, "open before reset")
		memCur.follow(oldSess, "").requireSuccess(t)
		assertMemoryInSnapshot(t, requestWith(t, memUp, "open before reset"), memFact)

		memCur.call(http.MethodDelete, "/api/memory", nil, http.StatusNoContent, nil)
		eventually(t, "reset sweep drained", func() bool {
			var status struct {
				Ready bool `json:"ready"`
				Valid bool `json:"valid_summary"`
				Cards int  `json:"max_thread_count"`
			}
			memCur.call(http.MethodGet, "/api/memory/readiness?min_consolidated_threads=1", nil, http.StatusOK, &status)
			return !status.Ready && !status.Valid && status.Cards == 0
		})
		assertMemoryDrainConverged(t, memDSN)
		memCur.terminate()

		memBack := startServerBin(t, prev, "mem-back", memDSN, filepath.Join(memDir, "back"), opts...)
		memBack.follow(memBack.send(oldSess.Branch, memPreset, "continue on prev"), "").requireSuccess(t)
		newOnBack := memBack.newTree(memPreset, "fresh on prev")
		memBack.follow(newOnBack, "").requireSuccess(t)
		if body := string(requestWith(t, memUp, "fresh on prev")); strings.Contains(body, memFact) {
			t.Fatalf("new session on rolled-back prev saw reset memory %q: %s", memFact, body)
		}
		memBack.terminate()

		memAgain := startServer(t, "mem-again", memDSN, filepath.Join(memDir, "again"), opts...)
		memAgain.follow(memAgain.send(oldSess.Branch, memPreset, "continue after reupgrade"), "").requireSuccess(t)
		if body := string(requestWith(t, memUp, "continue after reupgrade")); strings.Contains(body, memFact) {
			t.Fatalf("un-rebaked branch after re-upgrade still sent reset memory %q: %s", memFact, body)
		}
		eps := branchEpochs(memAgain.client, oldSess.Branch)
		if len(eps) < 2 || eps[len(eps)-1].Reason != "memory_scope_changed" {
			t.Fatalf("epochs after re-upgrade = %+v, want final memory_scope_changed rebake", eps)
		}
		memAgain.terminate()
	})
}

type rawRef struct {
	Branch string `json:"branch"`
	Seq    int64  `json:"seq"`
}

type rawHistoryEntry struct {
	Ref  rawRef          `json:"ref"`
	Kind string          `json:"kind"`
	V    int             `json:"v"`
	Body json.RawMessage `json:"body"`
}

type rawHistoryResp struct {
	Entries          []rawHistoryEntry `json:"entries"`
	InstructionsHash string            `json:"instructions_hash"`
}

func rawHistory(t *testing.T, c *client, branch string) rawHistoryResp {
	t.Helper()
	var out rawHistoryResp
	c.call(http.MethodGet, "/api/branches/"+branch+"/history", nil, http.StatusOK, &out)
	return out
}

func sessionInstructionsHash(t *testing.T, c *client, branch string) string {
	t.Helper()
	var out struct {
		InstructionsHash string `json:"instructions_hash"`
	}
	c.call(http.MethodGet, "/api/branches/"+branch+"/messages", nil, http.StatusOK, &out)
	return out.InstructionsHash
}

type branchMsgRow struct {
	No       int64 `json:"no"`
	ParentNo int64 `json:"parent_no"`
	Node     struct {
		ID    string `json:"id"`
		Role  string `json:"role"`
		Parts []struct {
			Type string `json:"t"`
			Text string `json:"text"`
		} `json:"parts"`
	} `json:"node"`
}

type branchMessagesResp struct {
	Messages     []branchMsgRow `json:"messages"`
	ContextStart *struct {
		No int64 `json:"no"`
	} `json:"context_start"`
	InstructionsHash string `json:"instructions_hash"`
}

func branchMessages(t *testing.T, c *client, branch, wantHash string) branchMessagesResp {
	t.Helper()
	var out branchMessagesResp
	c.call(http.MethodGet, "/api/branches/"+branch+"/messages", nil, http.StatusOK, &out)
	if out.InstructionsHash != wantHash {
		t.Fatalf("branch %s /messages instructions_hash = %q, want %q", branch, out.InstructionsHash, wantHash)
	}
	if len(out.Messages) == 0 {
		t.Fatalf("branch %s /messages returned 0 rows", branch)
	}
	var prevNo int64
	for i, row := range out.Messages {
		if row.No == 0 || row.ParentNo != prevNo {
			t.Fatalf("branch %s /messages row %d has no=%d parent_no=%d, want non-zero no and parent_no=%d",
				branch, i, row.No, row.ParentNo, prevNo)
		}
		prevNo = row.No
	}
	return out
}

func wireSystemText(t *testing.T, body []byte) string {
	t.Helper()
	var req struct {
		Messages []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		t.Fatalf("decode wire messages: %v", err)
	}
	var parts []string
	for _, m := range req.Messages {
		if m.Role != "system" {
			continue
		}
		if s, ok := m.Content.(string); ok {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, "\n")
}

func checkNativeEpochAndDelta(t *testing.T, c *client, branch, wantHash string, forbidLegacy bool) {
	t.Helper()
	h := rawHistory(t, c, branch)
	var sawEpoch, sawDelta bool
	for _, e := range h.Entries {
		switch e.Kind {
		case wire.KindContextEpoch:
			sawEpoch = true
		case wire.KindContextDelta:
			sawDelta = true
		case wire.KindNode:
			if forbidLegacy {
				var body struct {
					ContextEpoch json.RawMessage `json:"context_epoch"`
					ContextDelta json.RawMessage `json:"context_delta"`
				}
				if err := json.Unmarshal(e.Body, &body); err != nil {
					t.Fatalf("decode node body %s: %v", e.Body, err)
				}
				if len(body.ContextEpoch) > 0 || len(body.ContextDelta) > 0 {
					t.Fatalf("branch %s emitted legacy context node: %s", branch, e.Body)
				}
			}
		}
	}
	if !sawEpoch || !sawDelta {
		t.Fatalf("branch %s raw history sawEpoch=%v sawDelta=%v, want both", branch, sawEpoch, sawDelta)
	}
	if h.InstructionsHash != wantHash {
		t.Fatalf("branch %s /history instructions_hash = %q, want %q", branch, h.InstructionsHash, wantHash)
	}
	if got := sessionInstructionsHash(t, c, branch); got != wantHash {
		t.Fatalf("branch %s /messages instructions_hash = %q, want %q", branch, got, wantHash)
	}
}

func checkCompactionUpToNativeDelta(t *testing.T, c *client, branch, wantHash string) rawRef {
	t.Helper()
	h := rawHistory(t, c, branch)
	deltas := map[rawRef]bool{}
	var segUpTo rawRef
	var sawSeg, sawCompactEpoch bool
	for _, e := range h.Entries {
		switch e.Kind {
		case wire.KindContextDelta:
			deltas[e.Ref] = true
		case wire.KindSegment:
			var seg struct {
				UpTo rawRef `json:"up_to"`
			}
			if err := json.Unmarshal(e.Body, &seg); err != nil {
				t.Fatalf("decode segment body %s: %v", e.Body, err)
			}
			sawSeg, segUpTo = true, seg.UpTo
		case wire.KindContextEpoch:
			var ep struct {
				Reason string `json:"reason"`
			}
			if err := json.Unmarshal(e.Body, &ep); err != nil {
				t.Fatalf("decode epoch body %s: %v", e.Body, err)
			}
			if ep.Reason == wire.EpochReasonCompaction {
				sawCompactEpoch = true
			}
		}
	}
	if !sawSeg || !deltas[segUpTo] {
		t.Fatalf("branch %s compaction segment sawSeg=%v upTo=%+v not in native deltas %v", branch, sawSeg, segUpTo, deltas)
	}
	if !sawCompactEpoch {
		t.Fatalf("branch %s missing native compaction context_epoch", branch)
	}
	if h.InstructionsHash != wantHash {
		t.Fatalf("branch %s /history instructions_hash = %q, want %q", branch, h.InstructionsHash, wantHash)
	}
	if got := sessionInstructionsHash(t, c, branch); got != wantHash {
		t.Fatalf("branch %s /messages instructions_hash = %q, want %q", branch, got, wantHash)
	}
	return segUpTo
}

func checkDelegateForkAtNativeEpoch(t *testing.T, c *client, tree, parentBranch, wantHash string) (rawRef, string) {
	t.Helper()
	parentHist := rawHistory(t, c, parentBranch)
	var epochRef rawRef
	for _, e := range parentHist.Entries {
		if e.Kind == wire.KindContextEpoch {
			epochRef = e.Ref
			break
		}
	}
	if epochRef.Branch == "" {
		t.Fatalf("parent %s missing native context_epoch in raw history", parentBranch)
	}
	var treeMap struct {
		Branches []struct {
			ID     string  `json:"id"`
			Parent string  `json:"parent"`
			ForkAt *rawRef `json:"fork_at"`
			Kind   string  `json:"kind"`
		} `json:"branches"`
	}
	c.call(http.MethodGet, "/api/trees/"+tree+"/map", nil, http.StatusOK, &treeMap)
	var childBranch string
	for _, b := range treeMap.Branches {
		if b.Kind == "delegate" && b.Parent == parentBranch {
			if b.ForkAt == nil || *b.ForkAt != epochRef {
				t.Fatalf("delegate branch %s fork_at = %+v, want parent native epoch %+v", b.ID, b.ForkAt, epochRef)
			}
			childBranch = b.ID
			break
		}
	}
	if childBranch == "" {
		t.Fatalf("tree %s map missing delegate child of %s: %+v", tree, parentBranch, treeMap.Branches)
	}
	childHist := rawHistory(t, c, childBranch)
	sawInherited := false
	for _, e := range childHist.Entries {
		if e.Kind == wire.KindContextEpoch && e.Ref == epochRef {
			sawInherited = true
			break
		}
	}
	if !sawInherited {
		t.Fatalf("delegate child %s raw history missing inherited native epoch %+v", childBranch, epochRef)
	}
	if childHist.InstructionsHash != wantHash {
		t.Fatalf("delegate child %s /history instructions_hash = %q, want %q", childBranch, childHist.InstructionsHash, wantHash)
	}
	if got := sessionInstructionsHash(t, c, childBranch); got != wantHash {
		t.Fatalf("delegate child %s /messages instructions_hash = %q, want %q", childBranch, got, wantHash)
	}
	return epochRef, childBranch
}

// TestRollbackIdentityCompat: the release before the login rewrite still
// exchanged one-time stream tickets and read the profile's authority and
// avatar columns. A rollback onto it must keep working after this build
// migrated the database, so this release logs in and exchanges a ticket
// first, this build migrates and writes the account row back, and the
// ticket-era release then logs in, reads the profile and exchanges and
// redeems a ticket again. The ticket is one-time: a second redemption is
// refused.
func TestRollbackIdentityCompat(t *testing.T) {
	bin := os.Getenv(TicketServerEnv)
	if bin == "" {
		t.Skip(TicketServerEnv + " is not set; scripts/rollback-check.sh builds the last ticket-era release and sets it")
	}
	dsn := pgEngine.dsn(t)
	idp := oidctest.New(t, time.Now)
	const sub = "u-legacy"
	idp.SetAvatar(sub, []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDRlegacy"))
	idp.SetUser(sub, oidctest.User{Name: "Ann", Email: "ann@example.com", Picture: idp.AvatarURL(sub)})
	dir := t.TempDir()
	conf := authConf(t, idp, sub)

	old := startServerBin(t, bin, "ticket era", dsn, filepath.Join(dir, "old"), "-conf", conf)
	ticketEraLogin(t, old, idp, sub, "Ann")
	old.terminate()

	current := startServer(t, "current", dsn, filepath.Join(dir, "current"), "-conf", conf)
	addr := strings.TrimPrefix(current.client.base, "http://")
	session := login(t, idp, addr, addr, sub)
	if code, body := browser(newClient(t, addr, ""), session, nil)(http.MethodGet, "/api/auth/userinfo"); code != http.StatusOK ||
		!strings.Contains(string(body), `"name":"Ann"`) {
		t.Fatalf("this build reads the ticket-era profile as %d %s", code, body)
	}
	current.terminate()

	back := startServerBin(t, bin, "rolled back", dsn, filepath.Join(dir, "back"), "-conf", conf)
	ticketEraLogin(t, back, idp, sub, "Ann")
	back.terminate()
}

// authConf writes the old auth block pointing at idp and returns its path.
func authConf(t *testing.T, idp *oidctest.IdP, admin string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	body := "auth:\n  enabled: true\n  provider: " + idp.URL() + "\n  client_id: " + oidctest.ClientID +
		"\n  frontend_url: https://app.example\n  admin_subs: [" + admin + "]\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// ticketEraLogin logs in on a ticket-era server, reads the caller's
// profile and its avatar, then exchanges a stream ticket and redeems it
// once; the redeem is repeated and must be refused.
func ticketEraLogin(t *testing.T, p *proc, idp *oidctest.IdP, sub, name string) {
	t.Helper()
	addr := strings.TrimPrefix(p.client.base, "http://")
	cookies := ticketEraSession(t, addr, idp, sub)
	if code, body := ticketEraCall(t, addr, http.MethodGet, "/api/auth/userinfo", cookies); code != http.StatusOK ||
		!strings.Contains(string(body), `"name":"`+name+`"`) {
		t.Fatalf("the ticket-era release reads the profile as %d %s", code, body)
	}
	if code, body := ticketEraCall(t, addr, http.MethodGet, "/api/v1/user/"+sub+"/avatar", cookies); code != http.StatusOK || len(body) == 0 {
		t.Fatalf("the ticket-era release reads the avatar as %d (%d bytes)", code, len(body))
	}
	code, body := ticketEraCall(t, addr, http.MethodPost, "/auth/ticket", cookies)
	var issued struct {
		Ticket string `json:"ticket"`
	}
	if code != http.StatusOK || json.Unmarshal(body, &issued) != nil || issued.Ticket == "" {
		t.Fatalf("the ticket-era release issues a ticket as %d %s", code, body)
	}
	if code := redeemTicket(t, addr, issued.Ticket); code != http.StatusOK {
		t.Fatalf("the ticket-era release redeems its ticket as %d", code)
	}
	if code := redeemTicket(t, addr, issued.Ticket); code != http.StatusUnauthorized {
		t.Fatalf("a redeemed ticket works again: %d", code)
	}
}

// ticketEraSession runs the old login and returns its session cookies.
func ticketEraSession(t *testing.T, addr string, idp *oidctest.IdP, sub string) []*http.Cookie {
	t.Helper()
	l := get(t, "http://"+addr+"/api/auth/login?return_to=/chat", nil)
	if l.StatusCode != http.StatusFound || !strings.HasPrefix(l.Header.Get("Location"), idp.URL()) {
		t.Fatalf("ticket-era login = %d to %q", l.StatusCode, l.Header.Get("Location"))
	}
	back, err := url.Parse(idp.Approve(l.Header.Get("Location"), sub))
	if err != nil {
		t.Fatal(err)
	}
	cb := get(t, "http://"+addr+back.Path+"?"+back.RawQuery, l.Cookies())
	if cb.StatusCode != http.StatusFound {
		t.Fatalf("ticket-era callback = %d", cb.StatusCode)
	}
	cookies := cb.Cookies()
	for _, c := range cookies {
		if c.Name == "id_token" && c.Value != "" {
			return cookies
		}
	}
	t.Fatalf("ticket-era callback set no id_token: %v", cookies)
	return nil
}

// ticketEraCall is one request carrying the ticket-era session cookies.
func ticketEraCall(t *testing.T, addr, method, path string, cookies []*http.Cookie) (int, []byte) {
	t.Helper()
	req, err := http.NewRequest(method, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, b
}

// redeemTicket opens the activity stream with a one-time ticket and closes
// it as soon as it answers; 401 is a refused ticket.
func redeemTicket(t *testing.T, addr, ticket string) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+addr+"/activity/stream?ticket="+url.QueryEscape(ticket), nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := noRedirect.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.StatusCode
}

// isPreAPI reports whether p predates the unified /api/ mount of native routes
// (which also added /api/capabilities).
func isPreAPI(p *proc) bool {
	code, _ := p.do(http.MethodGet, "/api/capabilities", nil)
	return code == http.StatusNotFound
}

// machineIDs lists the ids of the user's machines.
func machineIDs(p *proc) []string {
	var out struct {
		Machines []struct {
			ID string `json:"id"`
		} `json:"machines"`
	}
	p.call(http.MethodGet, "/api/machines", nil, http.StatusOK, &out)
	var ids []string
	for _, m := range out.Machines {
		ids = append(ids, m.ID)
	}
	return ids
}

// TestSchemaAheadStaysReady: a server started on a database whose ledger
// holds a migration it does not know (as after a rollback past a release
// that migrated) logs it, stays ready and lists the component in /readyz's
// schema_ahead; on a level database the list is empty.
func TestSchemaAheadStaysReady(t *testing.T) {
	t.Parallel()
	dsn := pgEngine.dsn(t)
	dir := t.TempDir()
	first := startServer(t, "first", dsn, filepath.Join(dir, "first"))
	if got := schemaAhead(t, first); len(got) != 0 {
		t.Fatalf("level database: schema_ahead %v", got)
	}
	first.terminate()
	const warning = "database schema is newer than this binary"
	if strings.Contains(first.logs(), warning) {
		t.Errorf("unexpected schema warning on a level database:\n%s", first.logs())
	}

	top := injectSchemaAhead(t, dsn, "work")

	back := startServer(t, "older", dsn, filepath.Join(dir, "older"))
	got := schemaAhead(t, back)
	if len(got) != 1 || got[0].Component != "work" || got[0].Applied != top+1 || got[0].Known != top {
		t.Fatalf("schema_ahead %+v, want work at %d over %d", got, top+1, top)
	}
	back.terminate()
	if !strings.Contains(back.logs(), warning) {
		t.Errorf("missing schema warning on a newer database:\n%s", back.logs())
	}
}

// schemaAhead reads /readyz, which must answer 200.
func schemaAhead(t *testing.T, p *proc) []store.SchemaAhead {
	t.Helper()
	code, body := p.do(http.MethodGet, "/readyz", nil)
	var r struct {
		SchemaAhead *[]store.SchemaAhead `json:"schema_ahead"`
	}
	if err := json.Unmarshal(body, &r); err != nil || code != http.StatusOK || r.SchemaAhead == nil {
		t.Fatalf("readyz %d %s (%v), want 200 with schema_ahead", code, body, err)
	}
	return *r.SchemaAhead
}
