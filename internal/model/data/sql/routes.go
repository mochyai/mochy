package sql

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Routes implements app.RouteSource and app.ListingQuery.
type Routes struct{ db store.DB }

var (
	_ app.RouteSource  = (*Routes)(nil)
	_ app.ListingQuery = (*Routes)(nil)
)

func NewRoutes(db store.DB) *Routes { return &Routes{db: db} }

// Load reads the model, its bound channels, the order, the branch's chain,
// the manual switch and the owner's channel health in one snapshot. Bound
// channels that no longer exist are left out.
func (r *Routes) Load(ctx context.Context, owner kernel.OwnerID, model domain.ModelID, branch kernel.BranchID) (app.RouteInputs, error) {
	var in app.RouteInputs
	err := read(ctx, r.db, func(q query.Q) error {
		in = app.RouteInputs{RoutingPolicy: domain.DefaultRoutingPolicy()}
		s, err := loadModel(q, model, "id = ? AND owner IN (?, '')", string(model), string(owner))
		if err != nil {
			return err
		}
		in.Model = domain.RestoreCatalogModel(s)
		if in.Channels, err = loadChannels(q, s.Bindings); err != nil {
			return err
		}
		return loadRouteState(q, &in, owner, branch)
	})
	return in, err
}

// loadRouteState reads the owner's channel order, the branch's chain (none
// for a zero branch, which matches no row), the manual switch, the owner's
// routing policy and both system- and owner-scoped active channel failures in
// one statement; tag says which row is which.
func loadRouteState(q query.Q, in *app.RouteInputs, owner kernel.OwnerID, branch kernel.BranchID) error {
	o := string(owner)
	rows, err := q.Query(`SELECT 0 AS tag, pos AS n, channel_id AS s FROM model_channel_order WHERE owner = ?
		UNION ALL SELECT 1, 0, state FROM model_routes WHERE owner = ? AND branch_id = ?
		UNION ALL SELECT 2, manual_channel_switch, routing_policy FROM model_settings WHERE owner = ?
		UNION ALL SELECT 3, failed_at, channel FROM model_channel_failures WHERE owner = '' AND failed_at > cleared_at
		UNION ALL SELECT 4, failed_at, channel FROM model_channel_failures WHERE ? <> '' AND owner = ? AND failed_at > cleared_at
		ORDER BY tag, n`, o, o, string(branch), o, o, o)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var tag, n int64
		var s string
		if err := rows.Scan(&tag, &n, &s); err != nil {
			return err
		}
		switch tag {
		case 0:
			in.Order = append(in.Order, domain.ChannelID(s))
		case 1:
			if in.Route, err = decodeRoute(s); err != nil {
				return err
			}
		case 2:
			in.Manual = n != 0
			ov, err := decodeRoutingOverrides(s)
			if err != nil {
				return err
			}
			in.RoutingPolicy = domain.ApplyRoutingOverrides(domain.DefaultRoutingPolicy(), ov)
		case 3:
			in.Failures.Set(domain.SystemScope(), s, time.UnixMilli(n))
		case 4:
			in.Failures.Set(domain.OwnerScope(owner), s, time.UnixMilli(n))
		}
	}
	return rows.Err()
}

func loadChannels(q query.Q, bs []domain.ModelBinding) (map[domain.ChannelID]*domain.Channel, error) {
	out := make(map[domain.ChannelID]*domain.Channel, len(bs))
	if len(bs) == 0 {
		return out, nil
	}
	args := make([]any, len(bs))
	for i, b := range bs {
		args[i] = string(b.Channel)
	}
	marks := strings.TrimSuffix(strings.Repeat("?, ", len(bs)), ", ")
	// Resolution reads no unlinked ids, so these channels carry none; they
	// are never saved.
	rows, err := q.Query(`SELECT `+channelCols+` FROM model_channels WHERE id IN (`+marks+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		s, err := scanChannel(rows)
		if err != nil {
			return nil, err
		}
		out[s.ID] = domain.RestoreChannel(s)
	}
	return out, rows.Err()
}

// Keys reads the client keys of ids in one query.
func (r *Routes) Keys(ctx context.Context, ids []domain.ModelID) (map[domain.ModelID]string, error) {
	out := map[domain.ModelID]string{}
	err := read(ctx, r.db, func(q query.Q) error {
		args := make([]any, len(ids))
		for i, id := range ids {
			args[i] = string(id)
		}
		marks := strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", ")
		rows, err := q.Query(`SELECT id, client_key FROM model_catalog WHERE id IN (`+marks+`)`, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var id, key string
			if err := rows.Scan(&id, &key); err != nil {
				return err
			}
			out[domain.ModelID(id)] = key
		}
		return rows.Err()
	})
	return out, err
}

// Models lists Owner(owner) and System catalog models with full metadata and
// bindings in one query, by position and binding order. Available is whether
// some bound channel is enabled.
func (r *Routes) Models(ctx context.Context, owner kernel.OwnerID) ([]app.ModelEntry, error) {
	var out []app.ModelEntry
	err := read(ctx, r.db, func(q query.Q) error {
		out = nil
		rows, err := q.Query(`SELECT m.id, m.owner, m.name, m.caps, m.client_key, m.context_window, m.max_output, m.compaction_threshold, m.compaction_mode, m.reference_model, m.instructions, m.priority,
			m.version, m.description, m.user_created, CASE WHEN b.model_id IS NULL THEN 0 ELSE 1 END,
			COALESCE(b.channel_id, ''), COALESCE(b.upstream, ''), COALESCE(b.formats, 0),
			CASE WHEN c.state = ? THEN 1 ELSE 0 END
			FROM model_catalog m
			LEFT JOIN model_bindings b ON b.model_id = m.id
			LEFT JOIN model_channels c ON c.id = b.channel_id
			WHERE m.owner IN (?, '')
			ORDER BY m.owner = '', m.position, m.name, m.id, b.pos`,
			string(domain.StateEnabled), string(owner))
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var (
				id, rowOwner, name, caps, key, mode, ref, instr, prio, desc, ch, up string
				window, maxOut, compaction, version, userCreated, has, fs, enabled  int64
			)
			if err := rows.Scan(&id, &rowOwner, &name, &caps, &key, &window, &maxOut, &compaction, &mode, &ref, &instr, &prio, &version,
				&desc, &userCreated, &has, &ch, &up, &fs, &enabled); err != nil {
				return err
			}
			if len(out) == 0 || out[len(out)-1].ID != domain.ModelID(id) {
				c, err := decodeCaps(caps)
				if err != nil {
					return err
				}
				c.Limits.ContextWindow = int(window)
				c.Limits.MaxOutput = int(maxOut)
				var p priorityRow
				if err := json.Unmarshal([]byte(prio), &p); err != nil {
					return err
				}
				out = append(out, app.ModelEntry{
					ID:                  domain.ModelID(id),
					Key:                 key,
					Scope:               scopeOf(rowOwner),
					Name:                name,
					Description:         desc,
					ContextWindow:       int(window),
					MaxOutput:           int(maxOut),
					CompactionThreshold: int(compaction),
					CompactionMode:      domain.CompactionMode(mode),
					ReferenceModel:      ref,
					Instructions:        instr,
					Priority:            domain.Priority{Enabled: p.Enabled, Order: p.Order},
					Caps:                c,
					UserCreated:         userCreated != 0,
					Version:             int(version),
				})
			}
			cur := &out[len(out)-1]
			if has == 1 {
				cur.Bindings = append(cur.Bindings, domain.ModelBinding{
					Channel: domain.ChannelID(ch), Upstream: up, Formats: domain.FormatSet(fs),
				})
			}
			if enabled == 1 {
				cur.Available = true
			}
		}
		return rows.Err()
	})
	return out, err
}
