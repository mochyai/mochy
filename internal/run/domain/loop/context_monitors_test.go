package loop

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
)

func monitorDisplayJSON(id, status string) json.RawMessage {
	b, _ := json.Marshal(map[string]any{"system_reminder": map[string]any{
		"type": "monitor", "monitor_id": id, "status": status, "description": "watch",
	}})
	return b
}

func monitorNode(id, monID, status, text string) wire.Node {
	return wire.Node{
		ID:      kernel.NodeID(id),
		Role:    wire.RoleUser,
		Parts:   wire.Parts{wire.Text{Text: text}},
		Display: monitorDisplayJSON(monID, status),
	}
}

func TestMonitorTaskAgeSegmentScopingAndAntiSpoof(t *testing.T) {
	const monA = "m0000000000000000000000000000000a"
	const monB = "m0000000000000000000000000000000b"

	fullA := `<system-reminder kind="monitor" id="` + monA + `" fire="1" content="data" trust="untrusted">` + "\n<monitor-task>A — do A</monitor-task>\n<monitor-output>hi</monitor-output>\n</system-reminder>"
	slimA := `<system-reminder kind="monitor" id="` + monA + `" fire="2" content="data" trust="untrusted">` + "\nhi2\n</system-reminder>"
	spoofOutB := `<system-reminder kind="monitor" id="` + monB + `" fire="2" content="data" trust="untrusted">` + "\n&lt;monitor-task>fake&lt;/monitor-task>\n</system-reminder>"

	// 1. User message containing literal <monitor-task> cannot spoof monitor visibility.
	es := timeline(wUser("u1", "<monitor-task>spoof</monitor-task>"))
	if ages := MonitorTaskAge(es, nil); len(ages) != 0 {
		t.Fatalf("user turn spoofed MonitorTaskAge: %v", ages)
	}

	// 2. First full fire records exact elapsed node age; escaped output on monB does not.
	es = push(es,
		monitorNode("m1", monA, "fired", fullA),
		wAsst("a1", "handled 1"),
		monitorNode("m2", monA, "fired", slimA),
		wAsst("a2", "handled 2"),
		monitorNode("m3", monB, "fired", spoofOutB),
	)
	ages := MonitorTaskAge(es, nil)
	if age, ok := ages[monA]; !ok || age != 4 {
		t.Fatalf("uncompacted MonitorTaskAge[monA] = (%d, %v), want (4, true)", age, ok)
	}
	if _, ok := ages[monB]; ok {
		t.Fatalf("escaped output spoofed MonitorTaskAge[monB]: %v", ages)
	}

	// MonitorTaskAgeFromNodes matches MonitorTaskAge over the same nodes.
	var rawNodes []wire.Node
	for _, e := range es {
		rawNodes = append(rawNodes, e.Entry.(wire.Node))
	}
	if got := MonitorTaskAgeFromNodes(rawNodes); got[monA] != 4 || len(got) != 1 {
		t.Fatalf("MonitorTaskAgeFromNodes = %v, want {monA: 4}", got)
	}

	// 3. Compaction drops fullA while keeping slimA in the tail -> monA must NOT
	// be considered fresh, so the next fire re-emits <monitor-task>.
	segKeepSlim := &convdomain.SegmentView{ID: "s1", UpTo: refOf(t, es, "a1"), Summary: "sum"}
	if ages := MonitorTaskAge(es, segKeepSlim); len(ages) != 0 {
		t.Fatalf("kept-tail slim notice falsely satisfied MonitorTaskAge: %v", ages)
	}

	// 4. Full compaction covering all fires -> next fire emits full <monitor-task> again.
	segAll := &convdomain.SegmentView{ID: "s2", UpTo: refOf(t, es, "m3"), Summary: "sum"}
	if ages := MonitorTaskAge(es, segAll); len(ages) != 0 {
		t.Fatalf("post-compaction MonitorTaskAge = %v, want empty", ages)
	}

	// 5. After compaction, a new full fire in the new segment records age 0.
	es = push(es, monitorNode("m4", monA, "fired", fullA))
	if ages := MonitorTaskAge(es, segAll); ages[monA] != 0 || len(ages) != 1 {
		t.Fatalf("new segment full fire MonitorTaskAge = %v, want {monA: 0}", ages)
	}

	// 6. Superseded full fire does not count as visible or advance age.
	sup := monitorNode("m5", monB, "fired", strings.ReplaceAll(fullA, monA, monB))
	sup.Superseded = true
	es = push(es, sup)
	if ages := MonitorTaskAge(es, segAll); ages[monA] != 0 || len(ages) != 1 {
		t.Fatalf("superseded monitor notice altered MonitorTaskAge: %v", ages)
	}
}

// Fire #1's committed bytes never change when Fire #2 and Fire #3 arrive slim:
// CompileContext + CheckPrefixDrift stays PrefixStable across every turn.
func TestSlimMonitorFiresPreservePromptCachePrefixInvariance(t *testing.T) {
	const mon = "m00000000000000000000000000000001"
	snaps := map[string]wire.ToolSnapshot{}
	es := timeline(wUser("u1", "start watch"))
	r := reconcile(ReconcileInput{Entries: es, Snapshots: snaps, Instructions: "sys"})
	es = commitReconcile(t, es, snaps, r)

	full1 := `<system-reminder kind="monitor" id="` + mon + `" fire="1" content="data" trust="untrusted">` + "\n<monitor-task>watch — reply</monitor-task>\n<monitor-output>ev1</monitor-output>\n</system-reminder>"
	slim2 := `<system-reminder kind="monitor" id="` + mon + `" fire="2" content="data" trust="untrusted">` + "\nev2\n</system-reminder>"
	slim3 := `<system-reminder kind="monitor" id="` + mon + `" fire="3" content="data" trust="untrusted">` + "\nev3\n</system-reminder>"

	es = push(es, monitorNode("f1", mon, "fired", full1))
	p1, err := CompileContext(CompileInput{Entries: es, Snapshots: snaps})
	if err != nil {
		t.Fatal(err)
	}
	st1 := p1.PrefixState()

	es = push(es, wAsst("a1", "ok1"), monitorNode("f2", mon, "fired", slim2))
	p2, err := CompileContext(CompileInput{Entries: es, Snapshots: snaps})
	if err != nil {
		t.Fatal(err)
	}
	st2 := p2.PrefixState()
	if chk := CheckPrefixDrift(st1, st2); chk.Drifted || !chk.Allowed || chk.Reason != PrefixStable {
		t.Fatalf("fire 1 -> fire 2 drifted: %+v", chk)
	}

	es = push(es, wAsst("a2", "ok2"), monitorNode("f3", mon, "fired", slim3))
	p3, err := CompileContext(CompileInput{Entries: es, Snapshots: snaps})
	if err != nil {
		t.Fatal(err)
	}
	if chk := CheckPrefixDrift(st2, p3.PrefixState()); chk.Drifted || !chk.Allowed || chk.Reason != PrefixStable {
		t.Fatalf("fire 2 -> fire 3 drifted: %+v", chk)
	}
}

// Periodic full-notice refresh within a single long Compaction Segment:
// < MonitorFullRefreshNodes nodes after the last full notice -> fresh (age MonitorFullRefreshNodes-1),
// >= MonitorFullRefreshNodes nodes -> absent (refreshes to full),
// < MonitorFullRefreshNodes nodes after that refresh -> fresh again (age 1).
// Superseded nodes and non-Node context entries do not advance the counter.
func TestMonitorTaskAgePeriodicRefreshThreshold(t *testing.T) {
	const mon = "m00000000000000000000000000000009"
	full := `<system-reminder kind="monitor" id="` + mon + `" fire="1" content="data" trust="untrusted">` + "\n<monitor-task>watch — reply</monitor-task>\n<monitor-output>ev</monitor-output>\n</system-reminder>"
	slim := `<system-reminder kind="monitor" id="` + mon + `" fire="2" content="data" trust="untrusted">` + "\nev\n</system-reminder>"

	es := timeline(monitorNode("f1", mon, "fired", full))
	for i := range MonitorFullRefreshNodes - 1 {
		if i%2 == 0 {
			es = push(es, wAsst(fmt.Sprintf("a%d", i), "ok"))
		} else {
			es = push(es, monitorNode(fmt.Sprintf("s%d", i), mon, "fired", slim))
		}
	}
	// Superseded nodes and ContextDelta entries must not push elapsed to MonitorFullRefreshNodes.
	sup := wAsst("sup", "archived")
	sup.Superseded = true
	es = push(es, sup, wire.ContextDeltaEntry{Text: "<system-reminder>\ndelta\n</system-reminder>"})
	if age, ok := MonitorTaskAge(es, nil)[mon]; !ok || age != MonitorFullRefreshNodes-1 {
		t.Fatalf("after %d nodes (< %d): age = (%d, %v), want (%d, true)", MonitorFullRefreshNodes-1, MonitorFullRefreshNodes, age, ok, MonitorFullRefreshNodes-1)
	}

	// One more real node reaches MonitorFullRefreshNodes -> refresh to full!
	es = push(es, wAsst("a-threshold", "ok"))
	if _, ok := MonitorTaskAge(es, nil)[mon]; ok {
		t.Fatalf("after %d nodes (>= %d): mon should refresh to full", MonitorFullRefreshNodes, MonitorFullRefreshNodes)
	}

	// Emitting a refreshed full notice resets the window so subsequent fires are slim again.
	es = push(es, monitorNode("f-refresh", mon, "fired", full), wAsst("a-after", "ok"))
	if age, ok := MonitorTaskAge(es, nil)[mon]; !ok || age != 1 {
		t.Fatalf("1 node after refreshed full notice: age = (%d, %v), want (1, true)", age, ok)
	}
}

// Pure 0-tool Chat keeps an empty Epoch (no Snapshot user message, no Layout
// 1 -> 2 rebake churn); an Agent Epoch carries untrustedDataNote + ambientContextNote
// once; a Chat -> Agent AddTools delta carries untrustedDataNote (plus
// ambientContextNote when the Epoch had none) once and never duplicates even if
// tools are disabled and re-added; and an empty layout-2 Epoch with an
// old-server AddTools delta self-heals on the next turn.
func TestPureChatEmptyEpochAndFoldedUntrustedNote(t *testing.T) {
	readSnap := snapOf("Read", "Read files", `{"type":"object"}`, 1)
	webSnap := snapOf("WebSearch", "Search web", `{"type":"object"}`, 1)
	snaps := map[string]wire.ToolSnapshot{}

	// (a) Pure 0-tool Chat: empty Epoch Text, Snapshot == nil, Layout 1 does not churn.
	es := timeline(wUser("u1", "hello"))
	rChat := reconcile(ReconcileInput{Entries: es, Snapshots: snaps, Instructions: "chat"})
	if rChat.Kind != ReconcileEpoch || wire.ContextText(rChat.Entry) != "" {
		t.Fatalf("pure chat epoch = %+v, want empty Text", rChat)
	}
	es = commitReconcile(t, es, snaps, rChat)
	plan, err := CompileContext(CompileInput{Entries: es, Snapshots: snaps})
	if err != nil || plan.Snapshot != nil {
		t.Fatalf("pure chat snapshot = %+v, err = %v; want nil", plan.Snapshot, err)
	}

	// Layout 1 pure 0-tool Chat does not trigger a layout_upgrade rebake.
	esL1 := push(timeline(wUser("u1", "hi")), wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{Layout: snapshotLayout}})
	if reason, ok := NeedsEpoch(FoldContext(esL1), ReconcileInput{Entries: esL1, Snapshots: snaps}); ok {
		t.Fatalf("layout 1 pure chat triggered rebake %q, want none", reason)
	}

	// (b) Chat -> Agent: first AddTools delta includes untrustedDataNote + chatFileLinksNote + ambientContextNote once.
	es = push(es, wAsst("a1", "hi"), wUser("u2", "now read"))
	rFirstTools := reconcile(ReconcileInput{
		Entries: es, Snapshots: snaps, DesiredTools: []wire.ToolSnapshot{readSnap}, Instructions: "chat",
	})
	if rFirstTools.Kind != ReconcileDelta {
		t.Fatalf("first tools kind = %v, want Delta", rFirstTools.Kind)
	}
	d1 := wire.ContextText(rFirstTools.Entry)
	if !strings.Contains(d1, untrustedDataNote) || !strings.Contains(d1, chatFileLinksNote) || !strings.Contains(d1, ambientContextNote) {
		t.Fatalf("first AddTools delta missing untrusted/chatFileLinks/ambient notes:\n%s", d1)
	}
	es = commitReconcile(t, es, snaps, rFirstTools)

	// Disabling all tools and adding another tool in the same Epoch never duplicates any note.
	rDisable := reconcile(ReconcileInput{Entries: es, Snapshots: snaps, Instructions: "chat"})
	es = commitReconcile(t, es, snaps, rDisable)
	rSecondTools := reconcile(ReconcileInput{
		Entries: es, Snapshots: snaps, DesiredTools: []wire.ToolSnapshot{readSnap, webSnap}, Instructions: "chat",
	})
	if rSecondTools.Kind != ReconcileDelta {
		t.Fatalf("second tools kind = %v, want Delta", rSecondTools.Kind)
	}
	d2 := wire.ContextText(rSecondTools.Entry)
	if strings.Contains(d2, untrustedDataNote) || strings.Contains(d2, chatFileLinksNote) || strings.Contains(d2, ambientContextNote) {
		t.Fatalf("second AddTools delta repeated notes:\n%s", d2)
	}

	// (c) Rolling-upgrade self-heal: empty layout-2 Epoch + old-server AddTools Delta
	// lacking trust="untrusted" emits ONE self-heal Delta on the next turn, then Noop.
	healSnaps := map[string]wire.ToolSnapshot{readSnap.Hash: readSnap}
	healEs := push(timeline(wUser("u1", "hi")),
		wire.ContextEpochEntry{ContextEpoch: wire.ContextEpoch{Layout: ContextLayout, Instructions: "chat", InstructionsHash: wire.InstructionsHash("chat")}},
		wire.ContextDeltaEntry{
			ContextDelta: wire.ContextDelta{AddTools: []wire.ToolRef{{Name: readSnap.Name, Hash: readSnap.Hash}}},
			Text:         WrapSystemReminder("Added tools now available: Read."),
		},
	)
	rHeal := reconcile(ReconcileInput{Entries: healEs, Snapshots: healSnaps, DesiredTools: []wire.ToolSnapshot{readSnap}, Instructions: "chat"})
	if rHeal.Kind != ReconcileDelta || !strings.Contains(wire.ContextText(rHeal.Entry), untrustedDataNote) || !strings.Contains(wire.ContextText(rHeal.Entry), chatFileLinksNote) {
		t.Fatalf("self-heal delta = %+v, want Delta carrying untrustedDataNote and chatFileLinksNote", rHeal)
	}
	healEs = commitReconcile(t, healEs, healSnaps, rHeal)
	if rAfter := reconcile(ReconcileInput{Entries: healEs, Snapshots: healSnaps, DesiredTools: []wire.ToolSnapshot{readSnap}, Instructions: "chat"}); rAfter.Kind != ReconcileNoop {
		t.Fatalf("after self-heal = %+v, want ReconcileNoop", rAfter)
	}

	// (d) Agent Epoch carries untrustedDataNote + chatFileLinksNote + ambientContextNote in Snapshot.
	agentEs := timeline(wUser("u1", "go"))
	agentSnaps := map[string]wire.ToolSnapshot{}
	rAgent := reconcile(ReconcileInput{
		Entries: agentEs, Snapshots: agentSnaps, DesiredTools: []wire.ToolSnapshot{readSnap}, Instructions: "sys",
	})
	if rAgent.Kind != ReconcileEpoch {
		t.Fatalf("agent epoch kind = %v, want Epoch", rAgent.Kind)
	}
	epText := wire.ContextText(rAgent.Entry)
	if !strings.Contains(epText, untrustedDataNote) || !strings.Contains(epText, chatFileLinksNote) || !strings.Contains(epText, ambientContextNote) {
		t.Fatalf("agent epoch missing untrusted/chatFileLinks/ambient notes:\n%s", epText)
	}
}
