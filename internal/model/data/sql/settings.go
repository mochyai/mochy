package sql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// HintTopic is the pref hint topic of model's manual_channel_switch.
const HintTopic = "model"

// Settings implements app.SettingsRepo and app.DefaultsRepo.
type Settings struct{ db store.DB }

var (
	_ app.SettingsRepo = (*Settings)(nil)
	_ app.DefaultsRepo = (*Settings)(nil)
)

func NewSettings(db store.DB) *Settings { return &Settings{db: db} }

// lockOwner orders the owner-wide writes of one owner (resets, reorders,
// a new model's position): each reads the owner's rows and rewrites them,
// and on PG nothing else stops two of them from reading the same rows. It
// locks the owner's model_settings row, creating it with the default
// switch; SQLite's one writer already orders them.
func lockOwner(tx store.Tx, e store.Engine, owner string) error {
	if e != store.EnginePG {
		return nil
	}
	_, err := query.Of(tx).Exec(`INSERT INTO model_settings (owner, manual_channel_switch) VALUES (?, 0)
		ON CONFLICT (owner) DO UPDATE SET manual_channel_switch = model_settings.manual_channel_switch`, owner)
	return err
}

func (r *Settings) Materialized(ctx context.Context, owner kernel.OwnerID) (bool, error) {
	var n int64
	err := read(ctx, r.db, func(q query.Q) error {
		return q.QueryRow(`SELECT count(*) FROM model_defaults_done WHERE owner = ?`, string(owner)).Scan(&n)
	})
	return n > 0, err
}

// Materialize writes the marker first: a concurrent second writer blocks
// on it, inserts nothing and writes no rows.
func (r *Settings) Materialize(ctx context.Context, owner kernel.OwnerID, seed app.Seed) (bool, error) {
	var wrote bool
	err := write(ctx, r.db, func(tx store.Tx) error {
		wrote = false
		res, err := query.Of(tx).Exec(`INSERT INTO model_defaults_done (owner) VALUES (?) ON CONFLICT DO NOTHING`, string(owner))
		if err != nil {
			return err
		}
		if n, err := res.RowsAffected(); err != nil || n == 0 {
			return err
		}
		wrote = true
		if err := insertChannels(tx, owner, seed.Channels, seed.Placed); err != nil {
			return err
		}
		for _, m := range seed.Models {
			if err := insertModel(tx, m.Snapshot(), 1); err != nil {
				return err
			}
		}
		return nil
	})
	return wrote, err
}

// EnsureModels idempotently inserts any absent default models for owner under
// lockOwner so concurrent reads or unlocks never conflict.
func (r *Settings) EnsureModels(ctx context.Context, owner kernel.OwnerID, models []*domain.CatalogModel) error {
	if len(models) == 0 {
		return nil
	}
	return write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), string(owner)); err != nil {
			return err
		}
		for _, m := range models {
			if err := insertModelIfAbsent(tx, m.Snapshot(), 1); err != nil {
				return err
			}
		}
		return nil
	})
}

// insertChannels stores chans and the order of placed.
func insertChannels(tx store.Tx, owner kernel.OwnerID, chans []*domain.Channel, placed []domain.ChannelID) error {
	for _, c := range chans {
		if err := insertChannel(tx, c.Snapshot(), 1); err != nil {
			return err
		}
	}
	for i, id := range placed {
		if _, err := query.Of(tx).Exec(`INSERT INTO model_channel_order (owner, channel_id, pos) VALUES (?, ?, ?)`,
			string(owner), string(id), i); err != nil {
			return err
		}
	}
	return nil
}

func (r *Settings) ModelByKey(ctx context.Context, scope domain.Scope, key string) (*domain.CatalogModel, error) {
	var s domain.CatalogModelSnapshot
	err := read(ctx, r.db, func(q query.Q) error {
		var err error
		s, err = loadModel(q, domain.ModelID(key), "client_key = ? AND owner = ?", key, ownerCol(scope))
		return err
	})
	if err != nil {
		return nil, err
	}
	return domain.RestoreCatalogModel(s), nil
}

func (r *Settings) ChannelByKey(ctx context.Context, scope domain.Scope, key string) (*domain.Channel, error) {
	var s domain.ChannelSnapshot
	err := read(ctx, r.db, func(q query.Q) error {
		var err error
		if s, err = scanChannel(q.QueryRow(`SELECT `+channelCols+` FROM model_channels WHERE client_key = ? AND owner = ?`,
			key, ownerCol(scope))); err != nil {
			return err
		}
		return withUnlinked(q, []*domain.ChannelSnapshot{&s})
	})
	if err != nil {
		return nil, notFound(err, "channel", key)
	}
	return domain.RestoreChannel(s), nil
}

func (r *Settings) ManualSwitch(ctx context.Context, owner kernel.OwnerID) (bool, error) {
	st, err := r.OwnerSettings(ctx, owner)
	if err != nil {
		return false, err
	}
	return st.ManualChannelSwitch, nil
}

// SetManualSwitch stores the switch and publishes a pref hint after commit
// when it changed.
func (r *Settings) SetManualSwitch(ctx context.Context, owner kernel.OwnerID, on bool) error {
	_, err := r.UpdateOwnerSettings(ctx, owner, app.OwnerSettingsPatch{ManualChannelSwitch: &on})
	return err
}

// SetManualSwitchIn is SetManualSwitch inside tx.
func (r *Settings) SetManualSwitchIn(tx store.Tx, owner kernel.OwnerID, on bool) error {
	_, err := r.updateOwnerSettingsIn(tx, owner, app.OwnerSettingsPatch{ManualChannelSwitch: &on})
	return err
}

func scanOwnerSettings(q query.Q, owner kernel.OwnerID) (app.OwnerSettings, bool, error) {
	var (
		on, titleOn int64
		img, titleM string
	)
	err := q.QueryRow(`SELECT manual_channel_switch, default_image_model, title_summary_enabled, title_summary_model FROM model_settings WHERE owner = ?`,
		string(owner)).Scan(&on, &img, &titleOn, &titleM)
	if errors.Is(err, store.ErrNotFound) {
		return app.DefaultOwnerSettings(), false, nil
	}
	if err != nil {
		return app.OwnerSettings{}, false, err
	}
	return app.OwnerSettings{
		ManualChannelSwitch: on != 0,
		DefaultImageModel:   img,
		TitleSummaryEnabled: titleOn != 0,
		TitleSummaryModel:   titleM,
	}, true, nil
}

func (r *Settings) OwnerSettings(ctx context.Context, owner kernel.OwnerID) (app.OwnerSettings, error) {
	var out app.OwnerSettings
	err := read(ctx, r.db, func(q query.Q) error {
		out = app.DefaultOwnerSettings()
		st, _, err := scanOwnerSettings(q, owner)
		if err != nil {
			return err
		}
		out = st
		return nil
	})
	return out, err
}

func (r *Settings) OwnerSettingsIn(tx store.Tx, owner kernel.OwnerID) (app.OwnerSettings, error) {
	st, _, err := scanOwnerSettings(query.Of(tx), owner)
	return st, err
}

func (r *Settings) UpdateOwnerSettings(ctx context.Context, owner kernel.OwnerID, patch app.OwnerSettingsPatch) (app.OwnerSettings, error) {
	var out app.OwnerSettings
	err := write(ctx, r.db, func(tx store.Tx) error {
		next, err := r.updateOwnerSettingsIn(tx, owner, patch)
		if err != nil {
			return err
		}
		tx.OnCommit(func() { out = next })
		return nil
	})
	return out, err
}

func (r *Settings) updateOwnerSettingsIn(tx store.Tx, owner kernel.OwnerID, patch app.OwnerSettingsPatch) (app.OwnerSettings, error) {
	if err := lockOwner(tx, r.db.Engine(), string(owner)); err != nil {
		return app.OwnerSettings{}, err
	}
	cur, found, err := scanOwnerSettings(query.Of(tx), owner)
	if err != nil {
		return app.OwnerSettings{}, err
	}
	next := cur
	if patch.ManualChannelSwitch != nil {
		next.ManualChannelSwitch = *patch.ManualChannelSwitch
	}
	if patch.DefaultImageModel != nil {
		next.DefaultImageModel = *patch.DefaultImageModel
	}
	if patch.TitleSummaryEnabled != nil {
		next.TitleSummaryEnabled = *patch.TitleSummaryEnabled
	}
	if patch.TitleSummaryModel != nil {
		next.TitleSummaryModel = *patch.TitleSummaryModel
	}
	if next == cur && found {
		return next, nil
	}
	if _, err := query.Of(tx).Exec(`INSERT INTO model_settings (owner, manual_channel_switch, default_image_model, title_summary_enabled, title_summary_model) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (owner) DO UPDATE SET manual_channel_switch = excluded.manual_channel_switch, default_image_model = excluded.default_image_model, title_summary_enabled = excluded.title_summary_enabled, title_summary_model = excluded.title_summary_model`,
		string(owner), boolInt(next.ManualChannelSwitch), next.DefaultImageModel, boolInt(next.TitleSummaryEnabled), next.TitleSummaryModel); err != nil {
		return app.OwnerSettings{}, err
	}
	if next != cur {
		b, err := kernel.PrefHint{Owner: owner, Topic: HintTopic}.Encode()
		if err != nil {
			return app.OwnerSettings{}, err
		}
		if err := r.db.Hints().Publish(tx, kernel.PrefTopic, b); err != nil {
			return app.OwnerSettings{}, fmt.Errorf("model: publish pref hint: %w", err)
		}
	}
	return next, nil
}

func encodeRoutingOverrides(ov domain.RoutingOverrides) (string, error) {
	if ov.Empty() {
		return "", nil
	}
	b, err := json.Marshal(ov)
	return string(b), err
}

func decodeRoutingOverrides(raw string) (domain.RoutingOverrides, error) {
	if raw == "" {
		return domain.RoutingOverrides{}, nil
	}
	var ov domain.RoutingOverrides
	if err := json.Unmarshal([]byte(raw), &ov); err != nil {
		return domain.RoutingOverrides{}, fmt.Errorf("model: routing policy: %w", err)
	}
	return ov, nil
}

func (r *Settings) RoutingPolicy(ctx context.Context, owner kernel.OwnerID) (domain.RoutingOverrides, error) {
	var raw string
	err := read(ctx, r.db, func(q query.Q) error {
		raw = ""
		err := q.QueryRow(`SELECT routing_policy FROM model_settings WHERE owner = ?`, string(owner)).Scan(&raw)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		return err
	})
	if err != nil {
		return domain.RoutingOverrides{}, err
	}
	return decodeRoutingOverrides(raw)
}

func (r *Settings) UpdateRoutingPolicy(ctx context.Context, owner kernel.OwnerID,
	update func(cur domain.RoutingOverrides) (domain.RoutingOverrides, error)) (domain.RoutingOverrides, error) {
	var out domain.RoutingOverrides
	err := write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), string(owner)); err != nil {
			return err
		}
		var raw string
		err := query.Of(tx).QueryRow(`SELECT routing_policy FROM model_settings WHERE owner = ?`, string(owner)).Scan(&raw)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
		cur, err := decodeRoutingOverrides(raw)
		if err != nil {
			return err
		}
		next, err := update(cur)
		if err != nil {
			return err
		}
		encoded, err := encodeRoutingOverrides(next)
		if err != nil {
			return err
		}
		if _, err := query.Of(tx).Exec(`INSERT INTO model_settings (owner, manual_channel_switch, routing_policy) VALUES (?, 0, ?)
			ON CONFLICT (owner) DO UPDATE SET routing_policy = excluded.routing_policy`,
			string(owner), encoded); err != nil {
			return err
		}
		tx.OnCommit(func() { out = next })
		return nil
	})
	return out, err
}
