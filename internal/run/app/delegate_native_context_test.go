package app_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	convdomain "github.com/mochyai/mochy/internal/conversation/domain"
	execapp "github.com/mochyai/mochy/internal/execution/app"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/logicalclock"
	"github.com/mochyai/mochy/internal/toolrt"
	toolsdomain "github.com/mochyai/mochy/internal/tools/domain"
)

type recordingReplyModel struct {
	mu    sync.Mutex
	reply string
	seen  [][]*schema.Message
}

func (m *recordingReplyModel) Bind(context.Context, modelapp.CallSpec) (modelapp.Bound, error) {
	return modelapp.Bound{Model: m}, nil
}

func (m *recordingReplyModel) Generate(_ context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.Message, error) {
	m.mu.Lock()
	m.seen = append(m.seen, append([]*schema.Message(nil), in...))
	reply := m.reply
	m.mu.Unlock()
	out := schema.AssistantMessage(reply, nil)
	out.ResponseMeta = &schema.ResponseMeta{FinishReason: "stop"}
	return out, nil
}

func (m *recordingReplyModel) Stream(_ context.Context, in []*schema.Message, _ ...einomodel.Option) (*schema.StreamReader[*schema.Message], error) {
	m.mu.Lock()
	m.seen = append(m.seen, append([]*schema.Message(nil), in...))
	reply := m.reply
	m.mu.Unlock()
	frames := []*schema.Message{
		{Role: schema.Assistant, Content: reply},
		{Role: schema.Assistant, ResponseMeta: &schema.ResponseMeta{FinishReason: "stop"}},
	}
	return schema.StreamReaderFromArray(frames), nil
}

func (m *recordingReplyModel) WithTools([]*schema.ToolInfo) (einomodel.ToolCallingChatModel, error) {
	return m, nil
}

// A forked sub-agent admitted through run/app (TargetFork{Branch: parent} with
// no node id) succeeds when the parent's LastClosed is a native context entry
// followed by an open delegating assistant call: the child forks physically at
// the native entry, inherits its ContextEpoch, skips the parent's open call,
// and on its first boundary reconciles to Noop when env/instructions match or
// appends only a ContextDelta when they change.
func TestDelegateForkFromNativeContextEntry(t *testing.T) {
	t.Parallel()
	const baseInstructions = "inherited instructions"
	baseTime := time.Date(2026, time.November, 15, 12, 0, 0, 0, time.UTC)
	nextTime := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)

	webSearchSnap, err := toolrt.SnapshotOf(&schema.ToolInfo{
		Name: toolsdomain.ToolWebSearch,
		Desc: "Search the web",
	}, 1)
	if err != nil {
		t.Fatalf("snapshot WebSearch: %v", err)
	}

	cases := []struct {
		name         string
		instructions string
		tools        loop.ToolCatalog
		clockTime    time.Time
		wantDeltas   int
	}{
		{
			name:         "unchanged_env_noop",
			instructions: baseInstructions,
			tools:        noTools{},
			clockTime:    baseTime,
			wantDeltas:   0,
		},
		{
			name:         "changed_env_delta_only",
			instructions: "updated instructions",
			tools:        sendMsgTools{snap: webSearchSnap},
			clockTime:    nextTime,
			wantDeltas:   1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				parent := answered(t, r.fx, "parent-native")

				// Append a native ContextEpochEntry followed by an open assistant
				// tool-call node so parent.LastClosed is the native context entry
				// while parent.Head is the open delegating call.
				var epochRef, openRef wire.NodeRef
				if err := r.fx.Loop().InTx(ctx, func(ctx context.Context, _ store.Tx, l *actapp.Listing) error {
					lease := parent.Ref.Lease
					committed, head, err := r.fx.Loop().AppendEntries(ctx, l, parent.Branch, parent.Expected, &lease, []wire.Entry{
						wire.ContextEpochEntry{
							ContextEpoch: wire.ContextEpoch{
								Reason:       wire.EpochReasonInitial,
								Instructions: baseInstructions,
								Layout:       ldomain.ContextLayout,
							},
						},
						wire.Node{
							ID:   "open-delegate-call",
							Role: wire.RoleAssistant,
							Origin: wire.Origin{
								Run: parent.Ref.Run,
							},
							Parts: wire.Parts{
								wire.ToolCall{CallID: "call_delegate", Name: runapp.AgentTool, Args: `{"task":"child work","fork":true}`},
							},
						},
					})
					if err != nil {
						return err
					}
					epochRef = committed[0].Ref
					openRef = committed[1].Ref
					parent.Expected = head
					return nil
				}); err != nil {
					t.Fatalf("seed native epoch + open call: %v", err)
				}

				// Admit the forked delegate via run/app (admit_fork.go TargetFork{Branch: parent}).
				child := spawn(t, r, parent, runapp.DelegationIntent{
					Task:       "child work",
					Title:      "Forked",
					Fork:       true,
					Background: true,
					Call:       "call_delegate",
				})
				if child.Tree != parent.Tree || child.Branch == parent.Branch {
					t.Fatalf("child placement %s/%s, want tree %s distinct branch from %s",
						child.Tree, child.Branch, parent.Tree, parent.Branch)
				}

				// Verify physical fork point is parent's native context entry.
				var treeMap convdomain.TreeMap
				if err := r.fx.DB.InTx(ctx, func(ctx context.Context, tx store.Tx) error {
					var err error
					treeMap, _, err = r.fx.Conversation.ReadBind(tx).Branches().Map(ctx, parent.Tree)
					return err
				}); err != nil {
					t.Fatalf("read tree map: %v", err)
				}
				childRow, ok := treeMap.Rows[child.Branch]
				if !ok {
					t.Fatalf("child branch %s missing from tree map", child.Branch)
				}
				if childRow.Parent != parent.Branch || childRow.ForkAt != epochRef {
					t.Fatalf("child fork point = parent:%s at:%+v, want parent:%s at:%+v",
						childRow.Parent, childRow.ForkAt, parent.Branch, epochRef)
				}

				beforeChild, err := r.fx.Stores.Conversation.ReadMessages(ctx, child.Branch)
				if err != nil {
					t.Fatalf("read child history: %v", err)
				}
				sawEpoch, sawOpen := false, false
				for _, e := range beforeChild.View.Entries {
					if e.Ref == epochRef {
						if _, ok := e.Entry.(wire.ContextEpochEntry); !ok {
							t.Fatalf("inherited entry at %v is %T, want wire.ContextEpochEntry", e.Ref, e.Entry)
						}
						sawEpoch = true
					}
					if e.Ref == openRef {
						sawOpen = true
					}
				}
				if !sawEpoch || sawOpen {
					t.Fatalf("child history sawEpoch=%v sawOpen=%v, want true/false", sawEpoch, sawOpen)
				}

				// Drive the child run with a real loop.Driver.
				model := &recordingReplyModel{reply: "child done"}
				var ids atomic.Int32
				driver := loop.NewDriver(loop.Ports{
					History:     r.fx.Stores.Conversation,
					Inputs:      r.fx.Stores.Inbox,
					Settlements: loop.Settlements{Inbox: r.fx.Stores.Inbox, Exec: r.fx.Exec},
					Tools:       tc.tools,
					Worlds:      nilWorldResolver{},
					Execs:       execapp.NewToolExecs(r.fx.Exec),
					Models:      model,
					DB:          r.fx.DB,
				}, r.fx.Loop(), nil, loop.Options{
					NewNodeID: func() kernel.NodeID { return kernel.NodeID(fmt.Sprintf("child-n-%d", ids.Add(1))) },
					Clock:     logicalclock.New(tc.clockTime),
				})
				r.drive = func(in loop.DriveInput) (loop.DriveResult, error) {
					in.Spec.Config.Instructions = tc.instructions
					return driver.Drive(ctx, in)
				}

				claimedChild := claim(t, r.fx, child.ID, time.Minute)
				res := r.attempt(t, runapp.Attempt{Run: child.ID, Lease: claimedChild.Lease})
				if res.Kind != runapp.ResultDone {
					t.Fatalf("child attempt = %+v, want ResultDone", res)
				}

				if len(model.seen) != 1 || len(model.seen[0]) == 0 {
					t.Fatalf("model calls = %d, want 1", len(model.seen))
				}
				if gotSys := model.seen[0][0]; gotSys.Role != schema.System || gotSys.Content != tc.instructions {
					t.Fatalf("first system message = %+v, want instructions %q", gotSys, tc.instructions)
				}

				afterChild, err := r.fx.Stores.Conversation.ReadMessages(ctx, child.Branch)
				if err != nil {
					t.Fatalf("read child history after run: %v", err)
				}
				var childEpochs, childDeltas, legacyContextNodes int
				var gotDelta wire.ContextDelta
				for _, e := range afterChild.View.Entries {
					if e.Ref.Branch != child.Branch {
						continue
					}
					switch ce := e.Entry.(type) {
					case wire.ContextEpochEntry:
						childEpochs++
					case wire.ContextDeltaEntry:
						childDeltas++
						gotDelta = ce.ContextDelta
					case wire.Node:
						if ce.ContextEpoch != nil || ce.ContextDelta != nil {
							legacyContextNodes++
						}
					}
				}
				if legacyContextNodes != 0 {
					t.Fatalf("child emitted %d legacy context nodes, want 0", legacyContextNodes)
				}
				if childEpochs != 0 || childDeltas != tc.wantDeltas {
					t.Fatalf("child context entries: epochs=%d deltas=%d, want 0/%d", childEpochs, childDeltas, tc.wantDeltas)
				}
				if tc.wantDeltas == 1 {
					if gotDelta.SetInstructions == nil || *gotDelta.SetInstructions != tc.instructions {
						t.Fatalf("delta SetInstructions = %v, want %q", gotDelta.SetInstructions, tc.instructions)
					}
					if gotDelta.WebMonth != nextTime.Format("January 2006") {
						t.Fatalf("delta WebMonth = %q, want %q", gotDelta.WebMonth, nextTime.Format("January 2006"))
					}
					var sawDeltaMsg bool
					for _, m := range model.seen[0] {
						if m.Role == msg.RoleDeveloper && strings.Contains(m.Content, nextTime.Format("January 2006")) {
							sawDeltaMsg = true
						}
					}
					if !sawDeltaMsg {
						t.Fatalf("model did not receive rendered delta text for updated WebMonth")
					}
				}
			})
		})
	}
}
