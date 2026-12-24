package app_test

import (
	"testing"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/model/domain"
)

// officialCfg is a credited channel "ds" and a plain one, both serving
// flash.
func officialCfg() deployCfg {
	grant := 8.42
	listing := []app.SystemListing{{Model: "flash", Upstream: "deepseek-flash"}}
	return deployCfg{system: []app.SystemChannel{
		{ID: "ds", Name: "官方渠道", Label: "官方", Format: domain.FormatOpenAI, BaseURL: "https://ds.test",
			Key: kernel.NewSecret("k"), Models: listing, Grant: &grant},
		{ID: "plain", Name: "Plain", Format: domain.FormatOpenAI, BaseURL: "https://ds.test",
			Key: kernel.NewSecret("k"), Models: listing},
	}}
}

// Part of old TestOfficialChannelsList: each channel is listed with its
// label, its catalog models, the grant of one with credits (in
// micro-credits) and the owner's position for it; none is an empty list.
// The balance itself is usage's (host/compat/models TestOfficialBalances).
func TestOfficialChannelsList(t *testing.T) {
	t.Parallel()
	runCompat(t, officialCfg(), func(t *testing.T, e *compatEnv) {
		ctx, o := t.Context(), positionsEnv(t, e)
		if err := e.settings.ReorderChannels(ctx, o, []string{"a", "managed:plain", "b", "c"}); err != nil {
			t.Fatal(err)
		}
		got, err := e.settings.OfficialChannels(ctx, o)
		if err != nil || len(got) != 2 {
			t.Fatalf("channels %+v, %v", got, err)
		}
		ds, plain := got[0], got[1]
		if ds.Key != "managed:ds" || ds.Name != "官方渠道" || ds.Label != "官方" || len(ds.Models) != 1 || ds.Models[0] != "flash" ||
			ds.Grant == nil || *ds.Grant != 8_420_000 || ds.Position != nil {
			t.Fatalf("credited %+v", ds)
		}
		if plain.Key != "managed:plain" || plain.Label != "" || plain.Grant != nil || plain.Position == nil || *plain.Position != 1 {
			t.Fatalf("plain %+v", plain)
		}
	})
	runCompat(t, noDefaults(), func(t *testing.T, e *compatEnv) {
		if got, err := e.settings.OfficialChannels(t.Context(), newOwner()); err != nil || got == nil || len(got) != 0 {
			t.Fatalf("no channels: %+v, %v", got, err)
		}
	})
}
