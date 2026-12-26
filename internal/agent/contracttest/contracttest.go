// Package contracttest is the contract suite of the agent storage ports:
// Presets, Drafts (through Bind on the provider's own and the caller's Tx)
// and Promotions. A
// provider's test runs it on each engine through store/storetest/matrix.
package contracttest

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/testkit/contract"
)

// Ports is one provider on one migrated store. Tx opens the Tx the draft
// cases run in (store.DB is one) and Bind gives the Repos of a Tx, as a
// tail handler gets them. HintTopic is the topic the provider's writes
// publish on and Hints the bus they publish to; a provider without a bus
// leaves Hints nil and declares it in NotApplicable.
type Ports struct {
	Tx            store.Transactor
	Presets       app.Presets
	Promotions    app.Promotions
	Bind          func(store.Tx) app.Repos
	Hints         store.Hints
	HintTopic     string
	NotApplicable contract.NotApplicable
}

// Run runs every case on p. Each case works under owners and trees of its
// own, so cases share p's store.
func Run(t *testing.T, p Ports) {
	p.NotApplicable.Known(t, "Hints")
	for _, c := range []struct {
		name string
		fn   func(*testing.T, Ports)
	}{
		{"PresetCreateGet", presetCreateGet},
		{"PresetCreateRetry", presetCreateRetry},
		{"PresetNameUnique", presetNameUnique},
		{"PresetListPerOwner", presetListPerOwner},
		{"PresetSave", presetSave},
		{"PresetDelete", presetDelete},
		{"PresetHint", presetHint},
		{"DraftCreateEdit", draftCreateEdit},
		{"DraftDelete", draftDelete},
		{"DraftRollback", draftRollback},
		{"DraftNestedTx", draftNestedTx},
		{"DraftDeleteTree", draftDeleteTree},
		{"DraftHint", draftHint},
		{"Promote", promote},
		{"PromoteConflict", promoteConflict},
		{"PromoteNameTaken", promoteNameTaken},
		{"SaveAs", saveAs},
		{"SaveAsConflict", saveAsConflict},
	} {
		t.Run(c.name, func(t *testing.T) { c.fn(t, p) })
	}
}

// ownerOf is an owner no other case uses.
func ownerOf(t *testing.T, suffix string) kernel.OwnerID {
	r := strings.NewReplacer("/", "_", " ", "_", "#", "_")
	return kernel.OwnerID(r.Replace(t.Name()) + "_" + suffix)
}

func treeOf(t *testing.T, suffix string) kernel.TreeID {
	return kernel.TreeID(string(ownerOf(t, "tree")) + "_" + suffix)
}

// agentSpec is an agent-mode Spec with every field set.
func agentSpec(name string) domain.Spec {
	return domain.Spec{
		Name: name, Description: "desc " + name, Instructions: "be " + name,
		Model: "model-1", Thinking: kernel.ThinkingHigh, Mode: domain.ModeAgent,
		ToolGroups: []string{"fs", "web"}, Skills: []domain.SkillName{"pdf", "review-code"},
	}
}

func chatSpec(name string) domain.Spec {
	return domain.Spec{Name: name, Mode: domain.ModeChat}
}

func newPreset(t *testing.T, owner kernel.OwnerID, id domain.PresetID, s domain.Spec) domain.Preset {
	t.Helper()
	p, _, err := domain.NewPreset(owner, id, s)
	if err != nil {
		t.Fatalf("NewPreset %s: %v", id, err)
	}
	return p
}

func create(t *testing.T, p Ports, pr domain.Preset) domain.Preset {
	t.Helper()
	got, err := p.Presets.Create(context.Background(), pr)
	if err != nil {
		t.Fatalf("Create %s: %v", pr.ID(), err)
	}
	return got
}

func wantErr(t *testing.T, what string, err, want error) {
	t.Helper()
	if !errors.Is(err, want) {
		t.Fatalf("%s: err = %v, want %v", what, err, want)
	}
}

func must(t *testing.T, what string, err error) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// hintWait is how long a committed write's Hint may take to arrive.
const hintWait = 10 * time.Second
