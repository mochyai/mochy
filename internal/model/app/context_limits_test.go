package app

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
)

func TestCatalogSingleSourceContextWindowAndCompaction(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	owner := kernel.OwnerID("own_limits")
	scope := domain.OwnerScope(owner)
	cat := newFakeCatalog()
	svc := NewCatalog(cat, newFakeChannels(), nil)

	// Model created without window has 0 (unknown) everywhere — no fake 128K/8K.
	v, err := svc.CreateModel(ctx, CreateModelInput{Scope: scope, Key: "m-unknown", Name: "Unknown"})
	if err != nil {
		t.Fatal(err)
	}
	if v.ContextWindow != 0 || v.MaxOutput != 0 || v.Caps.Limits.ContextWindow != 0 || v.Caps.Limits.MaxOutput != 0 {
		t.Fatalf("unknown model limits = view(%d,%d) caps(%+v), want all 0", v.ContextWindow, v.MaxOutput, v.Caps.Limits)
	}
	caps, err := svc.Capabilities(ctx, owner, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if caps.ContextWindow != 0 || caps.MaxOutput != 0 || caps.CompactionThreshold != 0 {
		t.Fatalf("unknown Capabilities = %+v, want zero limits", caps)
	}

	// Updating context_window updates Capabilities().ContextWindow and auto compaction threshold.
	w := 200_000
	mo := 16_000
	v, err = svc.UpdateModel(ctx, UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, ContextWindow: &w, MaxOutput: &mo})
	if err != nil {
		t.Fatal(err)
	}
	if v.ContextWindow != 200_000 || v.MaxOutput != 16_000 {
		t.Fatalf("updated view = (%d,%d), want (200000,16000)", v.ContextWindow, v.MaxOutput)
	}
	caps, err = svc.Capabilities(ctx, owner, v.ID)
	if err != nil {
		t.Fatal(err)
	}
	if caps.ContextWindow != 200_000 || caps.MaxOutput != 16_000 || caps.CompactionThreshold != 160_000 {
		t.Fatalf("updated Capabilities = %+v, want (200000,16000,160000)", caps)
	}

	// Custom threshold > window is rejected.
	tooBig := 250_000
	if _, err := svc.UpdateModel(ctx, UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, CompactionThreshold: &tooBig}); !errors.Is(err, domain.ErrInvalidCompactionThreshold) {
		t.Fatalf("custom > window = %v, want ErrInvalidCompactionThreshold", err)
	}

	// Custom threshold within window succeeds and updates Capabilities().CompactionThreshold.
	custom := 150_000
	v, err = svc.UpdateModel(ctx, UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, CompactionThreshold: &custom})
	if err != nil {
		t.Fatal(err)
	}
	caps, err = svc.Capabilities(ctx, owner, v.ID)
	if err != nil || caps.CompactionThreshold != 150_000 {
		t.Fatalf("custom Capabilities = %+v (%v), want 150000", caps, err)
	}

	// Narrowing window below custom without adjusting threshold is rejected.
	narrow := 128_000
	if _, err := svc.UpdateModel(ctx, UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, ContextWindow: &narrow}); !errors.Is(err, domain.ErrInvalidCompactionThreshold) {
		t.Fatalf("narrow window below custom = %v, want ErrInvalidCompactionThreshold", err)
	}

	// Narrowing window while switching threshold back to Auto (0) succeeds in one update.
	auto := 0
	v, err = svc.UpdateModel(ctx, UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, ContextWindow: &narrow, CompactionThreshold: &auto})
	if err != nil {
		t.Fatal(err)
	}
	caps, err = svc.Capabilities(ctx, owner, v.ID)
	// 128K with maxOutput=16K: reserve=min(16K,24K,32K)=16K, 128K-2K-16K=110K; 0.85*128K=108.8K -> 108K.
	if err != nil || caps.ContextWindow != 128_000 || caps.CompactionThreshold != 108_000 {
		t.Fatalf("auto 128K/16K Capabilities = %+v (%v), want 128000/108000", caps, err)
	}

	// Narrowing window below silent max_output clamps max_output rather than failing.
	smallW := 8_000
	bigO := 16_000
	v, err = svc.UpdateModel(ctx, UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, ContextWindow: &smallW, MaxOutput: &bigO})
	if err != nil {
		t.Fatalf("narrow below max_output: %v", err)
	}
	if v.ContextWindow != 8_000 || v.MaxOutput != 8_000 {
		t.Fatalf("clamped limits = (%d,%d), want (8000,8000)", v.ContextWindow, v.MaxOutput)
	}
}

func TestCatalogCompactionModesReferenceAndInstructions(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	owner := kernel.OwnerID("own_modes")
	scope := domain.OwnerScope(owner)
	cat := newFakeCatalog()
	bundle := domain.NewBundleStore()
	if err := bundle.Apply([]byte(`{
		"version": 1,
		"catalog": [
			{"id": "model-tier-a", "name": "Model Tier A", "context_window": 1050000, "sweet_spot": 272000},
			{"id": "model-ref-b", "name": "Model Ref B", "context_window": 1000000, "sweet_spot": 400000}
		],
		"thinking_families": [
			{"name": "ref-b", "pattern": "^model-ref-", "official": ["low", "medium", "high", "xhigh", "max"]}
		]
	}`)); err != nil {
		t.Fatalf("Apply test bundle: %v", err)
	}
	svc := NewCatalog(cat, newFakeChannels(), nil, WithBundleStore(bundle))

	// Builtin model defaults to sweet spot (272K on 1.05M window).
	v, err := svc.CreateModel(ctx, CreateModelInput{
		Scope:         scope,
		Key:           "model-tier-a",
		Name:          "Model Tier A",
		ContextWindow: 1_050_000,
		Instructions:  "  Finish all steps before pausing.  ",
	})
	if err != nil {
		t.Fatal(err)
	}
	if v.CompactionMode != domain.CompactionModeSweet || v.CompactionThreshold != 0 || v.Instructions != "Finish all steps before pausing." {
		t.Fatalf("created builtin = %+v", v)
	}
	caps, err := svc.Capabilities(ctx, owner, v.ID)
	if err != nil || caps.CompactionThreshold != 272_000 || caps.Instructions != "Finish all steps before pausing." {
		t.Fatalf("builtin caps = %+v (%v)", caps, err)
	}

	// Switch to full mode (890K) while keeping stored threshold at 0.
	fullMode := domain.CompactionModeFull
	v, err = svc.UpdateModel(ctx, UpdateModelInput{Scope: scope, ID: v.ID, Version: v.Version, CompactionMode: &fullMode})
	if err != nil {
		t.Fatal(err)
	}
	caps, err = svc.Capabilities(ctx, owner, v.ID)
	if err != nil || v.CompactionMode != domain.CompactionModeFull || v.CompactionThreshold != 0 || caps.CompactionThreshold != 890_000 {
		t.Fatalf("full mode = view(%q,%d) caps(%d) err=%v", v.CompactionMode, v.CompactionThreshold, caps.CompactionThreshold, err)
	}

	// Custom relay model inherits sweet spot and official thinking ladder via reference_model.
	relay, err := svc.CreateModel(ctx, CreateModelInput{
		Scope:          scope,
		Key:            "my-relay-alias",
		Name:           "My Relay",
		ContextWindow:  1_000_000,
		ReferenceModel: "model-ref-b",
	})
	if err != nil {
		t.Fatal(err)
	}
	relayCaps, err := svc.Capabilities(ctx, owner, relay.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantLevels := []kernel.ThinkingLevel{kernel.ThinkingLow, kernel.ThinkingMedium, kernel.ThinkingHigh, kernel.ThinkingXhigh, kernel.ThinkingMax}
	if relayCaps.CompactionThreshold != 400_000 || !slices.Equal(relayCaps.Thinking.Levels, wantLevels) {
		t.Fatalf("relay caps = (threshold=%d, levels=%v), want (400000, %v)", relayCaps.CompactionThreshold, relayCaps.Thinking.Levels, wantLevels)
	}
}
