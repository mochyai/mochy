package app_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	einomodel "github.com/cloudwego/eino/components/model"
	"github.com/cloudwego/eino/schema"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/testkit"
)

// Model row 71: a key set, cleared and omitted gives has_api_key true,
// false and unchanged; no view carries the key.
func TestKeyTriState(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		const plain = "sk-secret-value-7777"
		v, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "p", BaseURL: "https://p.example",
			Format: domain.FormatOpenAI, Location: server, ClientKey: "prov-1", NoKey: true})
		if err != nil || v.HasKey {
			t.Fatalf("keyless create %+v %v", v, err)
		}
		var views []app.ChannelView
		v, err = e.channels.RotateKey(ctx, scope, v.ID, v.Version, app.Key{Plain: kernel.NewSecret(plain)})
		if err != nil || !v.HasKey || v.KeyHint != "7777" {
			t.Fatalf("set: %+v %v", v, err)
		}
		views = append(views, v)
		v, err = e.channels.Update(ctx, app.UpdateChannelInput{Scope: scope, ID: v.ID, Version: v.Version, ClearKey: true})
		if err != nil || v.HasKey {
			t.Fatalf("clear: %+v %v", v, err)
		}
		views = append(views, v)
		name := "renamed"
		v, err = e.channels.Update(ctx, app.UpdateChannelInput{Scope: scope, ID: v.ID, Version: v.Version, Name: &name})
		if err != nil || v.HasKey || v.Name != "renamed" {
			t.Fatalf("omitted: %+v %v", v, err)
		}
		list, _ := e.channels.List(ctx, scope)
		views = append(views, append(list, v)...)
		for _, w := range views {
			if s := fmt.Sprintf("%+v %#v", w, w); strings.Contains(s, plain) || strings.Contains(s, "secret-value") {
				t.Fatalf("view carries the key: %s", s)
			}
		}
	})
}

// Model row 80: reset deletes the owner's own channels and keys and the
// custom models left with no binding and no priority; default names and
// order come back. Model row 59 at the store: the routed custom model
// stays after the defaults.
func TestResetDeletesOwnChannelsAndUnboundModels(t *testing.T) {
	t.Parallel()
	runCompat(t, defaultsCfg(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		own := createChannel(t, e, o, "mine", server)
		custom, _ := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "custom", Name: "c"})
		bind(t, e, o, custom, own.ID, "c")
		prio := domain.Priority{Enabled: true}
		if _, err := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "kept", Name: "k",
			Priority: prio}); err != nil {
			t.Fatal(err)
		}
		gpt, _ := e.settings.ModelByKey(ctx, o, "gpt-4")
		renamed := "My GPT"
		if _, err := e.catalog.UpdateModel(ctx, app.UpdateModelInput{Scope: scope, ID: gpt.ID, Version: gpt.Version,
			Name: &renamed}); err != nil {
			t.Fatal(err)
		}
		if err := e.settings.ReorderModels(ctx, o, []string{"kept", "custom", "claude/sonnet", "gpt-4"}); err != nil {
			t.Fatal(err)
		}

		if err := e.settings.ResetChannels(ctx, o); err != nil {
			t.Fatal(err)
		}
		if _, err := e.settings.ChannelByKey(ctx, o, "mine"); err == nil {
			t.Fatal("own channel survived the reset")
		}
		if n := count(t, e.db, "model_channels", o); n != 0 {
			t.Fatalf("%d channels after reset", n)
		}
		if err := e.settings.ResetCatalog(ctx, o); err != nil {
			t.Fatal(err)
		}
		if got := listKeys(t, e, o); !slices.Equal(got, []string{"gpt-4", "claude/sonnet", "kept"}) {
			t.Fatalf("catalog after reset = %v", got)
		}
		gpt, _ = e.settings.ModelByKey(ctx, o, "gpt-4")
		if gpt.Name != "GPT-4" || len(gpt.Bindings) != 0 {
			t.Fatalf("default model after reset %+v", gpt)
		}
		if err := e.settings.ResetCatalog(ctx, o); err != nil {
			t.Fatal(err)
		}
		if got := listKeys(t, e, o); !slices.Equal(got, []string{"gpt-4", "claude/sonnet", "kept"}) {
			t.Fatalf("second reset = %v", got)
		}
	})
}

// Model row 49, first half: the preferred machine channel is offline, so
// the preview returns the second with a reason, and a real call is served
// by that same channel: the computer's attempts, which send nothing,
// record no usage.
func TestPreviewMatchesResolution(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)
		e.machines.owned = map[kernel.MachineID]bool{"mach-1": true}
		machine := domain.Location{Kind: egressdomain.LocationMachine, Machine: "mach-1"}
		mc := createChannel(t, e, o, "laptop", machine)
		sc := createChannel(t, e, o, "cloud", server)
		disabled := createChannel(t, e, o, "disabled", server)
		if _, err := e.channels.SetEnabled(ctx, scope, disabled.ID, disabled.Version, false); err != nil {
			t.Fatal(err)
		}
		m, _ := e.catalog.CreateModel(ctx, app.CreateModelInput{Scope: scope, Key: "gpt-4", Name: "GPT"})
		m = bind(t, e, o, m, mc.ID, "gpt-4")
		m = bind(t, e, o, m, sc.ID, "gpt-4")
		m = bind(t, e, o, m, disabled.ID, "gpt-4")

		p, err := e.router.Preview(ctx, o, m.ID, "", "")
		if err != nil {
			t.Fatal(err)
		}
		if len(p.Hops) != 3 || p.Hops[2].Available || p.Hops[2].Reason != domain.SkipDisabled || p.Hops[0].Available || p.Hops[0].Reason != domain.SkipMachineUnavailable ||
			p.Hops[0].Name != "ch laptop" || !p.Hops[1].Available || p.Hops[1].Key != "cloud" {
			t.Fatalf("hops = %+v", p.Hops)
		}
		b, err := e.router.Bind(ctx, app.CallSpec{Owner: o, Run: "run-1", Root: "run-1",
			Lease: kernel.LeaseRef{Key: "branch:b", Gen: 1}, Purpose: "chat", Model: m.ID})
		if err != nil {
			t.Fatal(err)
		}
		defer b.Release()
		// The chain runs as eino's failover does: the computer is retried,
		// then given up, and the server channel is tried.
		var model einomodel.BaseChatModel = b.Model
		for range 20 {
			_, err := model.Generate(ctx, []*schema.Message{schema.UserMessage("hi")})
			if err == nil {
				t.Fatal("generate succeeded through a failing client factory")
			}
			if !b.Failover.ShouldFailover(ctx, nil, err) {
				break
			}
			if model, _, err = b.Failover.GetFailoverModel(ctx, nil); err != nil {
				t.Fatal(err)
			}
		}
		if got := e.usage.channels; len(got) == 0 || got[0] != string(sc.ID) {
			t.Fatalf("real call channels = %v, preview said %s", got, sc.ID)
		}

		// Online, the machine channel is the first again.
		e.machines.online = map[kernel.MachineID]bool{"mach-1": true}
		if p, _ := e.router.Preview(ctx, o, m.ID, "", ""); !p.Hops[0].Available {
			t.Fatalf("online machine: %+v", p.Hops)
		}
		e.machines.online = nil
		sc, err = e.settings.ChannelByKey(ctx, o, "cloud")
		if err != nil {
			t.Fatal(err)
		}
		if _, err = e.channels.SetEnabled(ctx, scope, sc.ID, sc.Version, false); err != nil {
			t.Fatal(err)
		}
		if p, err := e.router.Preview(ctx, o, m.ID, "", ""); err != nil || len(p.Candidates) != 0 || len(p.Skipped) != 3 {
			t.Fatalf("all skipped: %+v %v", p, err)
		}
		if _, err := e.router.Preview(ctx, newOwner(), m.ID, "", ""); !errors.Is(err, app.ErrNotFound) {
			t.Fatalf("foreign preview: %v", err)
		}

		e.machines.owned = nil
		if _, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "x", Format: domain.FormatOpenAI,
			Location: machine, Key: app.Key{Plain: kernel.NewSecret("sk-xxxxx")}}); err == nil {
			t.Fatal("machine of another owner accepted")
		}
	})
}

// manual_channel_switch is held per owner and publishes a pref hint only
// when it changes.
func TestManualSwitch(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		sub, cancel := context.WithCancel(ctx)
		defer cancel()
		hints := e.db.Hints().Subscribe(sub, "account-pref-changed")
		for _, on := range []bool{true, true, false} {
			if err := e.settings.SetManualSwitch(ctx, o, on); err != nil {
				t.Fatal(err)
			}
			if got, err := e.settings.ManualSwitch(ctx, o); err != nil || got != on {
				t.Fatalf("ManualSwitch = %v %v, want %v", got, err, on)
			}
		}
		if other, _ := e.settings.ManualSwitch(ctx, newOwner()); other {
			t.Fatal("another owner sees the switch")
		}
		got := 0
		timeout := time.After(testkit.Patience)
		for got < 2 {
			select {
			case h := <-hints:
				if strings.Contains(string(h.Payload), string(o)) && strings.Contains(string(h.Payload), `"model"`) {
					got++
				}
			case <-timeout:
				t.Fatalf("got %d hints, want 2", got)
			}
		}
	})
}

func TestRoutingPolicySettingsAndChannels(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), newOwner()
		scope := domain.OwnerScope(o)

		// Default policy before any write.
		got, err := e.settings.RoutingPolicy(ctx, o)
		if err != nil || got != domain.DefaultRoutingPolicy() {
			t.Fatalf("default RoutingPolicy = %+v, %v", got, err)
		}

		// Partial update merges with defaults and persists across owners cleanly.
		sticky, auto := 1800, true
		updated, err := e.settings.UpdateRoutingPolicy(ctx, o, domain.RoutingOverrides{StickyTTLSec: &sticky, SlowTTFTAuto: &auto})
		if err != nil {
			t.Fatalf("UpdateRoutingPolicy: %v", err)
		}
		if updated.StickyTTL != 30*time.Minute || !updated.SlowTTFTAuto || updated.SlowTTFT != 20*time.Second || updated.FirstFrameTimeout != 120*time.Second {
			t.Fatalf("updated policy = %+v", updated)
		}
		if other, err := e.settings.RoutingPolicy(ctx, newOwner()); err != nil || other != domain.DefaultRoutingPolicy() {
			t.Fatalf("other owner policy = %+v, %v", other, err)
		}

		// Channel create, preserve on omit, replace, and clear overrides.
		chTTL := 900
		ch, err := e.channels.Create(ctx, app.CreateChannelInput{
			Scope:            scope,
			Name:             "primary",
			BaseURL:          "https://api.example.com/v1",
			Format:           domain.FormatOpenAI,
			Location:         domain.Location{Kind: egressdomain.LocationServer},
			NoKey:            true,
			RoutingOverrides: domain.RoutingOverrides{StickyTTLSec: &chTTL},
		})
		if err != nil {
			t.Fatalf("Create channel: %v", err)
		}
		if ch.RoutingOverrides.StickyTTLSec == nil || *ch.RoutingOverrides.StickyTTLSec != 900 {
			t.Fatalf("created overrides = %+v", ch.RoutingOverrides)
		}

		name := "renamed"
		ch, err = e.channels.Update(ctx, app.UpdateChannelInput{Scope: scope, ID: ch.ID, Version: ch.Version, Name: &name})
		if err != nil {
			t.Fatalf("Update preserve: %v", err)
		}
		if ch.RoutingOverrides.StickyTTLSec == nil || *ch.RoutingOverrides.StickyTTLSec != 900 {
			t.Fatalf("omit dropped overrides = %+v", ch.RoutingOverrides)
		}

		clearOv := domain.RoutingOverrides{}
		ch, err = e.channels.Update(ctx, app.UpdateChannelInput{Scope: scope, ID: ch.ID, Version: ch.Version, RoutingOverrides: &clearOv})
		if err != nil {
			t.Fatalf("Update clear: %v", err)
		}
		if !ch.RoutingOverrides.Empty() {
			t.Fatalf("clear kept overrides = %+v", ch.RoutingOverrides)
		}
	})
}
