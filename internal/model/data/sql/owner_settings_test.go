package sql

import (
	"testing"
	"time"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/app"
	"github.com/mochyai/mochy/internal/store"
)

func TestOwnerSettingsUpdateAndHint(t *testing.T) {
	t.Parallel()
	runMatrix(t, []repoCase{{"UpdateAndHint", func(t *testing.T, db store.DB) {
		ctx := t.Context()
		owner := kernel.OwnerID("owner-img-settings")
		s := NewSettings(db)

		st, err := s.OwnerSettings(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		if st.ManualChannelSwitch || st.DefaultImageModel != "" || !st.TitleSummaryEnabled || st.TitleSummaryModel != "" {
			t.Fatalf("initial OwnerSettings = %+v, want defaults with TitleSummaryEnabled=true", st)
		}

		sub := db.Hints().Subscribe(ctx, actdomain.PrefTopic)

		img := "img-default-a"
		st, err = s.UpdateOwnerSettings(ctx, owner, app.OwnerSettingsPatch{DefaultImageModel: &img})
		if err != nil {
			t.Fatal(err)
		}
		if st.ManualChannelSwitch || st.DefaultImageModel != img || !st.TitleSummaryEnabled || st.TitleSummaryModel != "" {
			t.Fatalf("after set image = %+v", st)
		}
		select {
		case raw := <-sub:
			h, err := actdomain.DecodePrefHint(raw.Payload)
			if err != nil || h.Owner != owner || h.Topic != HintTopic {
				t.Fatalf("hint = (%+v, %v)", h, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for pref hint on default_image_model change")
		}

		// Updating manual_channel_switch preserves default_image_model.
		on := true
		st, err = s.UpdateOwnerSettings(ctx, owner, app.OwnerSettingsPatch{ManualChannelSwitch: &on})
		if err != nil {
			t.Fatal(err)
		}
		if !st.ManualChannelSwitch || st.DefaultImageModel != img {
			t.Fatalf("after set manual = %+v", st)
		}

		// Re-reading returns both fields intact.
		got, err := s.OwnerSettings(ctx, owner)
		if err != nil {
			t.Fatal(err)
		}
		if got != st {
			t.Fatalf("re-read = %+v, want %+v", got, st)
		}

		// Clearing default_image_model preserves manual_channel_switch.
		empty := ""
		st, err = s.UpdateOwnerSettings(ctx, owner, app.OwnerSettingsPatch{DefaultImageModel: &empty})
		if err != nil {
			t.Fatal(err)
		}
		if !st.ManualChannelSwitch || st.DefaultImageModel != "" || !st.TitleSummaryEnabled {
			t.Fatalf("after clear = %+v", st)
		}

		// Updating title_summary_enabled and title_summary_model preserves other fields.
		off := false
		tm := "fast-title-model"
		st, err = s.UpdateOwnerSettings(ctx, owner, app.OwnerSettingsPatch{
			TitleSummaryEnabled: &off,
			TitleSummaryModel:   &tm,
		})
		if err != nil {
			t.Fatal(err)
		}
		if !st.ManualChannelSwitch || st.TitleSummaryEnabled || st.TitleSummaryModel != tm {
			t.Fatalf("after title settings update = %+v", st)
		}
	}}})
}
