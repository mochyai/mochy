package app_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	actapp "github.com/mochyai/mochy/internal/activity/app"
	agentapp "github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/data/skilldir"
	agentdomain "github.com/mochyai/mochy/internal/agent/domain"
	inboxapp "github.com/mochyai/mochy/internal/inbox/app"
	inboxdomain "github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	modelapp "github.com/mochyai/mochy/internal/model/app"
	modeldomain "github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/msg"
	"github.com/mochyai/mochy/internal/msg/wire"
	runapp "github.com/mochyai/mochy/internal/run/app"
	loop "github.com/mochyai/mochy/internal/run/app/loop"
	"github.com/mochyai/mochy/internal/run/domain"
	ldomain "github.com/mochyai/mochy/internal/run/domain/loop"
	"github.com/mochyai/mochy/internal/store"
)

// catalogStub is model's catalog of the image tests; it counts its reads.
type catalogStub struct {
	mu    sync.Mutex
	caps  map[modeldomain.ModelID]modelapp.Capabilities
	reads int
}

func (c *catalogStub) Capabilities(_ context.Context, _ kernel.OwnerID, id modeldomain.ModelID) (modelapp.Capabilities, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads++
	cap, ok := c.caps[id]
	if !ok {
		return modelapp.Capabilities{}, modelapp.ErrNotFound
	}
	return cap, nil
}

// read is how many times the catalog has been read.
func (c *catalogStub) read() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.reads
}

// set replaces model id's catalog entry.
func (c *catalogStub) set(id modeldomain.ModelID, caps modelapp.Capabilities) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.caps[id] = caps
}

// drop removes model id's catalog entry.
func (c *catalogStub) drop(id modeldomain.ModelID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.caps, id)
}

func testCatalog() *catalogStub {
	return &catalogStub{
		caps: map[modeldomain.ModelID]modelapp.Capabilities{
			"m-text": {
				Key:           "text-llm",
				Name:          "Text LLM",
				In:            []modeldomain.Modality{modeldomain.ModalityText},
				Out:           []modeldomain.Modality{modeldomain.ModalityText},
				SupportsTools: true,
			},
			"m-t2i": {
				Key:           "t2i-model",
				Name:          "T2I Model",
				In:            []modeldomain.Modality{modeldomain.ModalityText},
				Out:           []modeldomain.Modality{modeldomain.ModalityImage},
				SupportsTools: false,
				Image: &modeldomain.ImageCapabilities{
					AspectRatios: []string{"1:1", "16:9"},
					MaxN:         2,
				},
			},
			"m-i2i": {
				Key:           "i2i-model",
				Name:          "I2I Model",
				In:            []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
				Out:           []modeldomain.Modality{modeldomain.ModalityImage},
				SupportsTools: false,
				Image: &modeldomain.ImageCapabilities{
					AspectRatios:   []string{"1:1", "16:9"},
					MaxN:           2,
					MaxInputImages: 3,
				},
			},
			"m-i2i-one": {
				Key:           "i2i-one",
				Name:          "I2I Single",
				In:            []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
				Out:           []modeldomain.Modality{modeldomain.ModalityImage},
				SupportsTools: false,
				Image: &modeldomain.ImageCapabilities{
					MaxN:           1,
					MaxInputImages: 1,
				},
			},
			"m-i2i-none": {
				Key:           "i2i-none",
				Name:          "I2I None Declared",
				In:            []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
				Out:           []modeldomain.Modality{modeldomain.ModalityImage},
				SupportsTools: false,
				Image:         &modeldomain.ImageCapabilities{MaxN: 1},
			},
			"m-dual-notools": {
				Key:           "dual-no-tools",
				Name:          "Dual No Tools",
				In:            []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
				Out:           []modeldomain.Modality{modeldomain.ModalityText, modeldomain.ModalityImage},
				SupportsTools: false,
				Image: &modeldomain.ImageCapabilities{
					AspectRatios: []string{"1:1"},
					MaxN:         1,
				},
			},
		},
	}
}

// frozen is the config snapshot agent resolution freezes against models
// for a run of cfg's model, mode and image params.
func frozen(t *testing.T, models agentapp.ModelCatalog, cfg agentdomain.RunConfig) []byte {
	t.Helper()
	sel := agentapp.RunSelection{PresetID: agentdomain.BuiltinPrefix + string(cfg.Mode), Model: string(cfg.Model), ImageParams: cfg.ImageParams}
	rc, err := resolver(models).ForRun(ctx, owner, sel)
	if err != nil {
		t.Fatal(err)
	}
	return rc.Body
}

// resolver is agent resolution reading models' catalog.
func resolver(models agentapp.ModelCatalog) *agentapp.ResolveRunConfig {
	return agentapp.NewResolveRunConfig(nil, nil, nil, models, groupsFake{}, skilldir.Open(""), noUserSkills{})
}

// chatOn selects a chat run of model, with image params p when set.
func chatOn(model string, p *agentdomain.ImageParams) *runapp.AgentSelection {
	return &runapp.AgentSelection{PresetID: agentdomain.BuiltinPrefix + string(agentdomain.ModeChat), Model: model, ImageParams: p}
}

// resolving is an admission that resolves each selection against cat, as
// the server does; the rig's attempts read cat too.
func (r *rig) resolving(cat *catalogStub) *runapp.Admission {
	r.models = cat
	return runapp.NewAdmission(r.Runs, r.Stores.Conversation, runapp.Configs{Agents: resolver(cat), Runs: r.Runs},
		r.Stores, ownKeys{}, cat)
}

func TestAdmitImageModelCapabilitiesGuards(t *testing.T) {
	t.Parallel()
	own := func(n string) msg.MessageInputPart {
		return keyImage("u/" + string(owner) + "/images/uploaded/" + n + ".png")
	}
	cat := testCatalog()

	cases := []struct {
		name     string
		cfg      agentdomain.RunConfig
		msg      *msg.Message
		wantErr  error
		wantText string
	}{
		{
			name:    "agent mode rejected on pure image model",
			cfg:     agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeAgent},
			msg:     text("draw"),
			wantErr: domain.ErrModelAgentUnsupported,
		},
		{
			name:    "agent mode rejected on dual model without tools",
			cfg:     agentdomain.RunConfig{Model: "m-dual-notools", Mode: agentdomain.ModeAgent},
			msg:     text("draw"),
			wantErr: domain.ErrModelAgentUnsupported,
		},
		{
			name: "invalid aspect ratio rejected",
			cfg: agentdomain.RunConfig{
				Model:       "m-t2i",
				Mode:        agentdomain.ModeChat,
				ImageParams: &agentdomain.ImageParams{AspectRatio: "99:1"},
			},
			msg:     text("draw"),
			wantErr: domain.ErrInvalidImageParams,
		},
		{
			name:     "per model input image cap returns dynamic max 3",
			cfg:      agentdomain.RunConfig{Model: "m-i2i", Mode: agentdomain.ModeChat},
			msg:      withImages(own("a"), own("b"), own("c"), own("d")),
			wantErr:  domain.ErrImageTooMany,
			wantText: "max 3",
		},
		{
			name: "per model input image cap allows 3",
			cfg:  agentdomain.RunConfig{Model: "m-i2i", Mode: agentdomain.ModeChat},
			msg:  withImages(own("a"), own("b"), own("c")),
		},
		{
			name:    "image-only model declaring no input images refuses one",
			cfg:     agentdomain.RunConfig{Model: "m-i2i-none", Mode: agentdomain.ModeChat},
			msg:     withImages(own("a")),
			wantErr: domain.ErrModelImageUnsupported,
		},
		{
			name: "chat model with image output declaring no input cap takes images",
			cfg:  agentdomain.RunConfig{Model: "m-dual-notools", Mode: agentdomain.ModeChat},
			msg:  withImages(own("a"), own("b")),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			oneRig(t, func(t *testing.T, r *rig) {
				r.config.Body = frozen(t, cat, tc.cfg)
				r.config.Mode = tc.cfg.Mode
				before := r.runCount(t)
				_, err := r.imageAdmission(ownKeys{}, cat).AdmitRun(ctx, p1, runapp.AdmitRunInput{
					Target: domain.NewTree(), Key: "k1", Message: tc.msg,
				})
				if tc.wantErr == nil {
					if err != nil {
						t.Fatalf("AdmitRun unexpected err = %v", err)
					}
					return
				}
				if !errors.Is(err, tc.wantErr) {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
				if tc.wantText != "" && !strings.Contains(err.Error(), tc.wantText) {
					t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantText)
				}
				if r.runCount(t) != before {
					t.Fatal("refused admission wrote a run")
				}
			})
		})
	}
}

func TestRegenerateAnchorImageGuards(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	own := func(n string) msg.MessageInputPart {
		return keyImage("u/" + string(owner) + "/images/uploaded/" + n + ".png")
	}

	oneRig(t, func(t *testing.T, r *rig) {
		// Seed a branch whose user anchor carries 2 images.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-i2i", Mode: agentdomain.ModeChat})
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, cat)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target:  domain.NewTree(),
			Key:     "seed",
			Message: withImages(own("a"), own("b")),
		})
		if err != nil {
			t.Fatal(err)
		}
		// Finish the seed run so branch is idle.
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		beforeRuns := r.runCount(t)

		// Pure T2I model must reject regenerating image-attached anchor with zero branch pollution.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		if _, err := a.Regenerate(ctx, p1, runapp.RegenerateInput{Branch: out.Branch, Key: "regen-t2i"}); !errors.Is(err, domain.ErrModelImageUnsupported) {
			t.Fatalf("T2I regenerate err = %v, want ErrModelImageUnsupported", err)
		}
		if r.runCount(t) != beforeRuns {
			t.Fatal("rejected T2I regenerate created a run/branch")
		}

		// Pure I2I model with MaxInputImages=1 must reject 2-image anchor with dynamic max 1.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-i2i-one", Mode: agentdomain.ModeChat})
		if _, err := a.Regenerate(ctx, p1, runapp.RegenerateInput{Branch: out.Branch, Key: "regen-cap"}); !errors.Is(err, domain.ErrImageTooMany) || !strings.Contains(err.Error(), "max 1") {
			t.Fatalf("I2I cap regenerate err = %v, want ErrImageTooMany (max 1)", err)
		}
		if r.runCount(t) != beforeRuns {
			t.Fatal("rejected I2I cap regenerate created a run/branch")
		}

		// Text-only LLM MUST be allowed on image-attached anchor (Stage 1 projects anchor images to text refs).
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-text", Mode: agentdomain.ModeChat})
		if _, err := a.Regenerate(ctx, p1, runapp.RegenerateInput{Branch: out.Branch, Key: "regen-text"}); err != nil {
			t.Fatalf("text-only LLM regenerate err = %v, want nil", err)
		}
		if r.runCount(t) != beforeRuns+1 {
			t.Fatalf("text-only LLM regenerate runs = %d, want %d", r.runCount(t), beforeRuns+1)
		}
	})
}

func TestPureImageInboxIsolationAndFailureProgression(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	oneRig(t, func(t *testing.T, r *rig) {
		// Start an active pure-image run on a new branch.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, cat)
		active, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target: domain.NewTree(), Key: "active-img", Message: text("first picture"),
		})
		if err != nil {
			t.Fatal(err)
		}
		b := active.Branch

		// Queue item #1 (pure-image model m-t2i, 16:9) via Send.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{
			Model: "m-t2i", Mode: agentdomain.ModeChat,
			ImageParams: &agentdomain.ImageParams{AspectRatio: "16:9", N: 1},
		})
		q1, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "q1", Message: text("second picture")})
		if err != nil || !q1.Queued {
			t.Fatalf("q1 = %+v, %v; want queued", q1, err)
		}

		// Queue item #2 (pure-image model m-i2i, 1:1) via SendNow -> must downgrade to Queued (run_end).
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{
			Model: "m-i2i", Mode: agentdomain.ModeChat,
			ImageParams: &agentdomain.ImageParams{AspectRatio: "1:1", N: 2},
		})
		q2, err := runapp.NewSendNow(a).Do(ctx, p1, runapp.SendInput{Branch: b, Key: "q2", Message: text("third picture")})
		if err != nil || !q2.Queued {
			t.Fatalf("q2 SendNow = %+v, %v; want downgraded queued", q2, err)
		}

		// Queue item #3 (normal text LLM) while active pure-image run is still running.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-text", Mode: agentdomain.ModeChat})
		q3, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "q3", Message: text("now summarize")})
		if err != nil || !q3.Queued {
			t.Fatalf("q3 = %+v, %v; want queued", q3, err)
		}

		// Inspect queued turns: all 3 must be run_end (Queued), items #1/#2 expose frozen model & image_params,
		// and isolated item #1 cannot be promoted via SetDelivery.
		items, err := r.Inbox.Pending(ctx, b)
		if err != nil || len(items) != 3 {
			t.Fatalf("pending items = %d, %v; want 3", len(items), err)
		}
		for i, it := range items {
			if it.Delivery() != inboxdomain.DeliverRunEnd {
				t.Fatalf("item %d delivery = %s, want run_end", i, it.Delivery())
			}
		}
		v1 := inboxapp.TurnViewOf(ctx, nil, owner, items[0])
		if v1.Model != "t2i-model" || v1.ImageParams == nil || v1.ImageParams.AspectRatio != "16:9" {
			t.Fatalf("turn view #1 = %+v", v1)
		}
		v2 := inboxapp.TurnViewOf(ctx, nil, owner, items[1])
		if v2.Model != "i2i-model" || v2.ImageParams == nil || v2.ImageParams.AspectRatio != "1:1" || v2.ImageParams.N != 2 {
			t.Fatalf("turn view #2 = %+v", v2)
		}
		if _, err := inboxapp.NewSetDelivery(r.Stores.InboxDeps()).Do(ctx, p1, items[0].ID(), inboxdomain.DeliverNow); !errors.Is(err, inboxdomain.ErrNotPromotable) {
			t.Fatalf("SetDelivery on isolated turn = %v, want ErrNotPromotable", err)
		}

		// Finish active run.
		r.attempt(t, runapp.Attempt{Run: active.Run, Lease: r.lease(t, active.Run)})

		w := runapp.NewWakes(a, r.Stores.Inbox)
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}

		// Wake #1: claims ONLY item #1 (limit=1), WokenFor == items[0].Seq, frozen config = m-t2i + 16:9.
		if err := w.WakeOnFacts(ctx, job, "wake-1"); err != nil {
			t.Fatal(err)
		}
		if rem := r.pendingTurns(t, b); rem != 2 {
			t.Fatalf("pending after wake #1 = %d, want 2", rem)
		}
		run1, err := r.Runs.Last(ctx, b)
		if err != nil || run1.WokenFor != int64(items[0].Seq()) {
			t.Fatalf("wake #1 run = %+v, err=%v; want WokenFor=%d", run1, err, items[0].Seq())
		}
		cfg1, err := agentapp.DecodeRunConfig(run1.Config.Body)
		if err != nil || cfg1.Model != "m-t2i" || cfg1.ImageParams == nil || cfg1.ImageParams.AspectRatio != "16:9" {
			t.Fatalf("wake #1 frozen config = %+v, %v", cfg1, err)
		}

		// Item #1 FAILS! Subsequent items #2 and #3 must STILL wake via DecideWake.
		r.drive = func(loop.DriveInput) (loop.DriveResult, error) { return ended(ldomain.OutcomeFailed), nil }
		lease1 := steal(t, r.fx, kernel.WriterKey(b), "")
		r.attempt(t, runapp.Attempt{Run: run1.ID, Lease: lease1})
		release(t, r.fx, lease1)

		// Wake #2: claims ONLY item #2, frozen config = m-i2i + 1:1 + N=2.
		if err := w.WakeOnFacts(ctx, job, "wake-2"); err != nil {
			t.Fatal(err)
		}
		if rem := r.pendingTurns(t, b); rem != 1 {
			t.Fatalf("pending after wake #2 = %d, want 1", rem)
		}
		run2, err := r.Runs.Last(ctx, b)
		if err != nil || run2.ID == run1.ID || run2.WokenFor != int64(items[1].Seq()) {
			t.Fatalf("wake #2 run = %+v (prev %s), err=%v; want WokenFor=%d", run2, run1.ID, err, items[1].Seq())
		}
		cfg2, err := agentapp.DecodeRunConfig(run2.Config.Body)
		if err != nil || cfg2.Model != "m-i2i" || cfg2.ImageParams == nil || cfg2.ImageParams.N != 2 {
			t.Fatalf("wake #2 frozen config = %+v, %v", cfg2, err)
		}
		r.drive = drivesDone
		lease2 := steal(t, r.fx, kernel.WriterKey(b), "")
		r.attempt(t, runapp.Attempt{Run: run2.ID, Lease: lease2})
		release(t, r.fx, lease2)

		// Wake #3: claims remaining normal item #3 (m-text).
		if err := w.WakeOnFacts(ctx, job, "wake-3"); err != nil {
			t.Fatal(err)
		}
		if rem := r.pendingTurns(t, b); rem != 0 {
			t.Fatalf("pending after wake #3 = %d, want 0", rem)
		}
		run3, err := r.Runs.Last(ctx, b)
		if err != nil || run3.ID == run2.ID {
			t.Fatalf("wake #3 run = %+v, %v", run3, err)
		}
		cfg3, err := agentapp.DecodeRunConfig(run3.Config.Body)
		if err != nil || cfg3.Model != "m-text" {
			t.Fatalf("wake #3 frozen config = %+v, %v", cfg3, err)
		}
	})
}

func TestNormalWakeStopsBeforeIsolatedPureImageItem(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	oneRig(t, func(t *testing.T, r *rig) {
		b := r.idle(t, "seed").Branch
		a := r.imageAdmission(ownKeys{}, cat)

		// Queue [normal1, isolated pure-image 2, normal3].
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-text", Mode: agentdomain.ModeChat})
		if _, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "n1", Message: text("normal 1"), Queue: true}); err != nil {
			t.Fatal(err)
		}
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		if _, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "p2", Message: text("pure 2"), Queue: true}); err != nil {
			t.Fatal(err)
		}
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-text", Mode: agentdomain.ModeChat})
		if _, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "n3", Message: text("normal 3"), Queue: true}); err != nil {
			t.Fatal(err)
		}

		w := runapp.NewWakes(a, r.Stores.Inbox)
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}

		// Wake #1: claims ONLY normal1, stops right before pure 2.
		if err := w.WakeOnFacts(ctx, job, "w1"); err != nil {
			t.Fatal(err)
		}
		if rem := r.pendingTurns(t, b); rem != 2 {
			t.Fatalf("pending after normal wake = %d, want 2 (pure2 + normal3)", rem)
		}
		run1, err := r.Runs.Last(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		lease1 := steal(t, r.fx, kernel.WriterKey(b), "")
		r.attempt(t, runapp.Attempt{Run: run1.ID, Lease: lease1})
		release(t, r.fx, lease1)

		// Wake #2: claims ONLY pure 2.
		if err := w.WakeOnFacts(ctx, job, "w2"); err != nil {
			t.Fatal(err)
		}
		if rem := r.pendingTurns(t, b); rem != 1 {
			t.Fatalf("pending after pure wake = %d, want 1 (normal3)", rem)
		}
	})
}

func enqueueTaskNotice(t *testing.T, r *rig, b kernel.BranchID, key, text string) inboxdomain.Item {
	t.Helper()
	var it inboxdomain.Item
	err := r.Stores.Loop().InTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
		var eerr error
		it, _, eerr = inboxapp.EnqueueIn(ctx, r.Stores.Inbox.Bind(tx, inboxapp.Listed{List: l}), r.Clock.Now(), inboxapp.NewItem{
			Owner: owner, Branch: b, Kind: inboxdomain.TaskNotice, Mode: inboxdomain.Queued,
			Content: inboxdomain.Content{
				Text:   text,
				Notice: inboxdomain.Notice{Source: "background_task:x1", Status: "completed"},
			},
			Key: inboxdomain.IdempotencyKey(key),
		})
		return eerr
	})
	if err != nil {
		t.Fatal(err)
	}
	return it
}

func TestWakeTaskNoticeDoesNotTriggerPureImageRun(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	oneRig(t, func(t *testing.T, r *rig) {
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, cat)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target: domain.NewTree(), Key: "pure-1", Message: text("draw a cat"),
		})
		if err != nil {
			t.Fatal(err)
		}
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		b := out.Branch

		// Pure-image user node carries immutable {"pure_image":true} display marker.
		h, err := r.Stores.Conversation.BranchRows(ctx, owner, b)
		if err != nil || len(h.Rows) != 1 || !strings.Contains(string(h.Rows[0].Node.Display), `"pure_image":true`) {
			t.Fatalf("pure-image user node display = %+v, err=%v", h.Rows, err)
		}

		// Background TaskNotice arrives after the pure-image run finishes.
		notice := enqueueTaskNotice(t, r, b, "bg-done", "background task finished")
		beforeRuns := r.runCount(t)
		w := runapp.NewWakes(a, r.Stores.Inbox)
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
		if err := w.WakeOnFacts(ctx, job, "wake-notice-only"); err != nil {
			t.Fatal(err)
		}
		if r.runCount(t) != beforeRuns {
			t.Fatalf("TaskNotice after pure-image run admitted %d run(s), want 0", r.runCount(t)-beforeRuns)
		}

		// Queueing an isolated pure-image turn behind that TaskNotice wakes ONLY
		// that pure-image turn, leaving the TaskNotice pending for the next LLM turn.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-i2i", Mode: agentdomain.ModeChat})
		if _, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "pure-2", Message: text("draw a dog"), Queue: true}); err != nil {
			t.Fatal(err)
		}
		if err := w.WakeOnFacts(ctx, job, "wake-pure-behind-notice"); err != nil {
			t.Fatal(err)
		}
		if r.runCount(t) != beforeRuns+1 {
			t.Fatalf("runs = %d, want %d", r.runCount(t), beforeRuns+1)
		}
		pending, err := r.Inbox.Pending(ctx, b)
		if err != nil || len(pending) != 1 || pending[0].ID() != notice.ID() {
			t.Fatalf("remaining pending = %+v, err=%v; want only TaskNotice %s", pending, err, notice.ID())
		}
	})
}

// An isolated non-pure-image Turn (e.g. oversized-pixel cloud_pull turn)
// queued behind a TaskNotice on a pure-image branch must be claimed via
// planFirstTurn with isolated=true instead of looping on errWakeHeadChanged
// because the TaskNotice sits at inbox head.
func TestWakePureImageIsolatedTextTurnBehindTaskNoticeNoLivelock(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	oneRig(t, func(t *testing.T, r *rig) {
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, cat)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target: domain.NewTree(), Key: "pure-seed", Message: text("draw a cat"),
		})
		if err != nil {
			t.Fatal(err)
		}
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})
		b := out.Branch

		notice := enqueueTaskNotice(t, r, b, "bg-done-2", "background task finished")

		// Queue an isolated non-pure-image Turn behind the TaskNotice (as an
		// oversized-pixel turn does): planWakeBatch stops at TaskNotice with
		// config=nil, ResolveWithLast resolves pure-image m-t2i, and
		// planFirstTurn picks this Turn with isolated=true.
		textCfg := domain.ConfigSnapshot{
			Body:     frozen(t, cat, agentdomain.RunConfig{Model: "m-text", Mode: agentdomain.ModeChat}),
			Mode:     agentdomain.ModeChat,
			FgWindow: r.config.FgWindow,
		}
		encCfg, err := domain.EncodeTurnConfig(textCfg, nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := r.Stores.Loop().InTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
			_, _, eerr := inboxapp.EnqueueIn(ctx, r.Stores.Inbox.Bind(tx, inboxapp.Listed{List: l}), r.Clock.Now(), inboxapp.NewItem{
				Owner:   owner,
				Branch:  b,
				Kind:    inboxdomain.Turn,
				Mode:    inboxdomain.Queued,
				Key:     "text-isolated-behind-notice",
				Content: inboxdomain.Content{Text: "now summarize", Isolated: true},
				Config:  encCfg,
			})
			return eerr
		}); err != nil {
			t.Fatal(err)
		}

		beforeRuns := r.runCount(t)
		w := runapp.NewWakes(a, r.Stores.Inbox)
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
		if err := w.WakeOnFacts(ctx, job, "wake-isolated-behind-notice"); err != nil {
			t.Fatalf("WakeOnFacts = %v, want clean admission without errWakeHeadChanged", err)
		}
		if r.runCount(t) != beforeRuns+1 {
			t.Fatalf("runs = %d, want %d", r.runCount(t), beforeRuns+1)
		}
		pending, err := r.Inbox.Pending(ctx, b)
		if err != nil || len(pending) != 1 || pending[0].ID() != notice.ID() {
			t.Fatalf("remaining pending = %+v, err=%v; want only TaskNotice %s", pending, err, notice.ID())
		}
	})
}

func TestWakeHeadWithdrawalAndEmptyQueueNeverRedraws(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	oneRig(t, func(t *testing.T, r *rig) {
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, cat)
		out, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target: domain.NewTree(), Key: "seed-pure", Message: text("draw a cat"),
		})
		if err != nil {
			t.Fatal(err)
		}
		b := out.Branch

		// Queue q1 (m-t2i 16:9) and q2 (m-i2i 1:1) while seed-pure runs.
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{
			Model: "m-t2i", Mode: agentdomain.ModeChat,
			ImageParams: &agentdomain.ImageParams{AspectRatio: "16:9", N: 1},
		})
		q1, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "q1", Message: text("prompt 1")})
		if err != nil || !q1.Queued {
			t.Fatalf("q1 = %+v, %v", q1, err)
		}
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{
			Model: "m-i2i", Mode: agentdomain.ModeChat,
			ImageParams: &agentdomain.ImageParams{AspectRatio: "1:1", N: 2},
		})
		q2, err := a.Send(ctx, p1, runapp.SendInput{Branch: b, Key: "q2", Message: text("prompt 2")})
		if err != nil || !q2.Queued {
			t.Fatalf("q2 = %+v, %v", q2, err)
		}
		r.attempt(t, runapp.Attempt{Run: out.Run, Lease: r.lease(t, out.Run)})

		// Withdraw q1 before wake: WakeOnFacts must admit q2 under q2's own config (m-i2i, 1:1, n=2).
		if err := inboxapp.NewWithdrawItem(r.Stores.InboxDeps()).Do(ctx, p1, inboxdomain.ItemID(q1.Item)); err != nil {
			t.Fatal(err)
		}
		w := runapp.NewWakes(a, r.Stores.Inbox)
		job := runapp.WakeJob{Kind: runapp.WakeBranch, Owner: owner, Branch: b}
		if err := w.WakeOnFacts(ctx, job, "wake-after-withdraw"); err != nil {
			t.Fatal(err)
		}
		last, err := r.Runs.Last(ctx, b)
		if err != nil {
			t.Fatal(err)
		}
		cfg, err := agentapp.DecodeRunConfig(last.Config.Body)
		if err != nil || cfg.Model != "m-i2i" || cfg.ImageParams == nil || cfg.ImageParams.AspectRatio != "1:1" || cfg.ImageParams.N != 2 {
			t.Fatalf("wake config after q1 withdraw = %+v, %v; want q2 m-i2i 1:1 n=2", cfg, err)
		}
		r.attempt(t, runapp.Attempt{Run: last.ID, Lease: r.lease(t, last.ID)})

		// Verify a wake admission plan targeting a withdrawn head rolls back completely (0 runs written).
		before := r.runCount(t)
		plan := runapp.AdmissionPlan{
			Owner: owner, Branch: b, Tree: out.Tree, Key: "stale-wake",
			Target: domain.ExistingBranch(b), PureImage: true,
			WakeHead: inboxdomain.ItemID(q1.Item), WakeSeq: 1,
			Run: &domain.Record{
				ID: "r_stale", Owner: owner, Tree: out.Tree, Branch: b,
				Kind: domain.KindWake, AdmitKey: "stale-wake", Config: last.Config,
				Lineage: domain.Lineage{Root: "r_stale", RootBranch: b},
			},
			WorkItemID: "w_stale", RootBranch: b,
		}
		if _, err := r.Stores.Admit(ctx, plan); err == nil {
			t.Fatal("stale-head wake plan unexpectedly committed")
		}
		if r.runCount(t) != before {
			t.Fatalf("stale-head wake plan wrote a run: %d -> %d", before, r.runCount(t))
		}
	})
}

func TestRegenerateSiblingBranchAssistantAnchorChecksUserNode(t *testing.T) {
	t.Parallel()
	cat := testCatalog()
	oneRig(t, func(t *testing.T, r *rig) {
		// Seed root branch b1 with text-only user node u1 (no user images).
		r.config.Body = frozen(t, cat, agentdomain.RunConfig{Model: "m-t2i", Mode: agentdomain.ModeChat})
		r.config.Mode = agentdomain.ModeChat
		a := r.imageAdmission(ownKeys{}, cat)
		out1, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target:  domain.NewTree(),
			Key:     "b1-seed",
			Message: text("draw a lighthouse"),
		})
		if err != nil {
			t.Fatal(err)
		}
		r.attempt(t, runapp.Attempt{Run: out1.Run, Lease: r.lease(t, out1.Run)})

		// Append an assistant node carrying an output image on b1.
		var asstNo int64
		err = r.Stores.Loop().InTx(ctx, func(ctx context.Context, tx store.Tx, l *actapp.Listing) error {
			key := kernel.WriterKey(out1.Branch)
			_, done := r.Stores.Process.Hold(ctx, key)
			defer done()
			lease, lerr := r.Stores.Leases.Acquire(tx, key)
			if lerr != nil {
				return lerr
			}
			_, aerr := r.Stores.Loop().AppendAtHead(ctx, l, out1.Branch, lease, []wire.Node{{
				ID:     "a_img_out",
				Role:   wire.RoleAssistant,
				Origin: wire.Origin{Run: out1.Run},
				Parts:  wire.Parts{wire.Image{Key: "u/" + string(owner) + "/out.png", Mime: "image/png"}},
			}})
			if aerr != nil {
				return aerr
			}
			return r.Stores.Leases.Release(tx, lease)
		})
		if err != nil {
			t.Fatal(err)
		}
		rows, err := r.Stores.Conversation.BranchRows(ctx, owner, out1.Branch)
		if err != nil || len(rows.Rows) != 2 {
			t.Fatalf("b1 rows = %+v, %v", rows, err)
		}
		asstNo = rows.Rows[1].No

		// Fork sibling branch b2 from root with a different text turn so asstNo is ONLY on sibling b1.
		out2, err := a.AdmitRun(ctx, p1, runapp.AdmitRunInput{
			Target:  domain.ForkFromRoot(out1.Tree),
			Key:     "b2-fork",
			Message: text("sibling prompt"),
		})
		if err != nil {
			t.Fatal(err)
		}
		r.attempt(t, runapp.Attempt{Run: out2.Run, Lease: r.lease(t, out2.Run)})

		// Regenerate from b2 targeting sibling b1's assistant node asstNo with pure T2I (m-t2i).
		// Must inspect u1 (0 images), NOT a_img_out (1 output image), so pure T2I MUST succeed!
		if _, err := a.Regenerate(ctx, p1, runapp.RegenerateInput{
			Branch: out2.Branch,
			Tree:   out1.Tree,
			AtNo:   asstNo,
			Key:    "regen-sibling-asst",
		}); err != nil {
			t.Fatalf("regenerate targeting sibling assistant node = %v; want nil (user anchor has 0 images)", err)
		}
	})
}
