package app_test

import (
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

var (
	claudeBase = domain.Endpoint{Mode: domain.EndpointBase, URL: "https://relay.test/claude"}
	chatFull   = domain.Endpoint{Mode: domain.EndpointFull, URL: "https://relay.test/v2/chat?api-version=1"}
	geminiFull = domain.Endpoint{Mode: domain.EndpointFull, URL: "https://relay.test/g/{model}:{method}"}
)

// An update without endpoints keeps them, a map replaces them and {} clears
// them. Validation and format pruning belong to the same update: a refusal
// changes no field, and a prune is one saved version.
func TestEndpointUpdateIsAtomic(t *testing.T) {
	t.Parallel()
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		ctx, scope := t.Context(), domain.OwnerScope(newOwner())
		v, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "relay", BaseURL: "https://relay.test/v1",
			Format: domain.FormatOpenAI, Location: server, NoKey: true,
			Formats:   []domain.Format{domain.FormatOpenAI, domain.FormatAnthropic, domain.FormatGoogle},
			Endpoints: domain.Endpoints{domain.FormatAnthropic: claudeBase, domain.FormatOpenAI: chatFull}})
		if err != nil {
			t.Fatal(err)
		}
		update := func(step string, in app.UpdateChannelInput, want domain.Endpoints, wantErr error) {
			t.Helper()
			in.Scope, in.ID, in.Version = scope, v.ID, v.Version
			got, err := e.channels.Update(ctx, in)
			if !errors.Is(err, wantErr) {
				t.Fatalf("%s: %v, want %v", step, err, wantErr)
			}
			if err == nil {
				v = got
			}
			list, err := e.channels.List(ctx, scope)
			if err != nil {
				t.Fatal(err)
			}
			if len(list) != 1 || !maps.Equal(list[0].Endpoints, want) {
				t.Fatalf("%s: stored %v, want %v", step, list, want)
			}
		}
		renamed := "renamed"
		update("without endpoints keeps", app.UpdateChannelInput{Name: &renamed},
			domain.Endpoints{domain.FormatAnthropic: claudeBase, domain.FormatOpenAI: chatFull}, nil)
		replaced := domain.Endpoints{domain.FormatGoogle: geminiFull, domain.FormatAnthropic: claudeBase}
		update("a map replaces", app.UpdateChannelInput{Endpoints: &replaced}, replaced, nil)
		version := v.Version
		pruned := domain.Endpoints{domain.FormatAnthropic: claudeBase}
		update("formats alone prune", app.UpdateChannelInput{Formats: []domain.Format{domain.FormatOpenAI, domain.FormatAnthropic}}, pruned, nil)
		if v.Version != version+1 {
			t.Fatalf("format pruning took version %d to %d, want one save", version, v.Version)
		}
		bad := domain.Endpoints{domain.FormatAnthropic: claudeBase}
		update("checked against new formats", app.UpdateChannelInput{Formats: []domain.Format{domain.FormatGoogle}, Endpoints: &bad},
			pruned, domain.ErrInvalidEndpoints)
		empty := domain.Endpoints{}
		update("an empty map clears", app.UpdateChannelInput{Endpoints: &empty}, domain.Endpoints{}, nil)
		before := v
		for _, in := range []domain.Endpoints{
			{"soap": claudeBase},
			{domain.FormatGoogle: {Mode: domain.EndpointFull, URL: "https://relay.test/{model}:generateContent"}},
			{domain.FormatOpenAI: {Mode: "path", URL: "https://relay.test"}},
		} {
			name := "changed"
			update("refused", app.UpdateChannelInput{Name: &name, Endpoints: &in}, domain.Endpoints{}, domain.ErrInvalidEndpoints)
			if _, err := e.channels.Create(ctx, app.CreateChannelInput{Scope: scope, Name: "bad", BaseURL: "https://x.test",
				Format: domain.FormatOpenAI, Location: server, NoKey: true, Endpoints: in}); !errors.Is(err, domain.ErrInvalidEndpoints) {
				t.Fatalf("create with %v: %v", in, err)
			}
		}
		list, err := e.channels.List(ctx, scope)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 1 || list[0].Name != before.Name || list[0].Version != before.Version ||
			!slices.Equal(list[0].Formats, before.Formats) || !maps.Equal(list[0].Endpoints, before.Endpoints) {
			t.Fatalf("a refused write changed the channels: %+v", list)
		}
	})
}
