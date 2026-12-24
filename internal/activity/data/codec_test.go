package data

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/msg/wire"
)

// Stored inherited marks keep their message numbers across round-trip while
// staying compatible in both directions with rows whose inherited objects had
// no message number field.
func TestInheritedResponderCodecCompatibility(t *testing.T) {
	t.Parallel()
	e := domain.Entry{
		Owner:  "alice",
		Tree:   "t",
		Branch: "child",
		Parent: "root",
		Origin: domain.OriginUser,
		ForkAt: wire.NodeRef{Branch: "root", Seq: 3},
		ForkNo: 2,
		Inherited: []domain.ResponderMark{
			{No: 2, Responder: domain.Responder{Mode: "chat", Model: "model-a"}},
		},
		Marks: []domain.ResponderMark{
			{No: 4, Responder: domain.Responder{Mode: domain.ModeAgent, Agent: "writer", Model: "model-b"}},
		},
	}
	body, err := encodeEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	got, err := (entryCols{owner: "alice", tree: "t", branch: "child", body: body}).entry()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(got.Inherited, e.Inherited) || !slices.Equal(got.Marks, e.Marks) {
		t.Fatalf("round-trip inherited=%+v marks=%+v", got.Inherited, got.Marks)
	}

	// Rollback compatibility: an older binary decoding inherited as []responderCol.
	var oldShape struct {
		Inherited []responderCol `json:"inherited"`
	}
	if err := json.Unmarshal([]byte(body), &oldShape); err != nil {
		t.Fatalf("unmarshal into legacy shape: %v", err)
	}
	if len(oldShape.Inherited) != 1 || oldShape.Inherited[0].Model != "model-a" {
		t.Fatalf("legacy shape inherited=%+v", oldShape.Inherited)
	}

	// Forward compatibility: an older stored row whose inherited objects lack "no".
	legacyBody := `{"origin":"user","last_activity_at":"2026-10-30T12:00:00Z","fork_branch":"root","fork_seq":3,"fork_no":2,"inherited":[{"mode":"chat","model":"model-old"}]}`
	legacy, err := (entryCols{owner: "alice", tree: "t", branch: "child", body: legacyBody}).entry()
	if err != nil {
		t.Fatalf("decode legacy body: %v", err)
	}
	wantOld := []domain.Responder{{Mode: "chat", Model: "model-old"}}
	if !slices.Equal(domain.Responders(legacy), wantOld) {
		t.Fatalf("legacy responders=%+v, want %+v", domain.Responders(legacy), wantOld)
	}
	// A root fork (AtNo 0) from even a legacy row drops inherited responders.
	cs := domain.Fold([]domain.Entry{legacy}, domain.BranchForked{
		Branch: "root-edit", Parent: "child", Owner: "alice", Tree: "t",
		ForkAt: wire.NodeRef{Branch: "root", Seq: 1}, AtNo: 0, Origin: domain.OriginUser,
	})
	for _, c := range cs {
		if c.Entry.Branch == "root-edit" && len(domain.Responders(c.Entry)) != 0 {
			t.Fatalf("root fork from legacy entry inherited responders: %+v", domain.Responders(c.Entry))
		}
	}
}
