package sql

import (
	"encoding/json"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// capsRow is the stored JSON form of domain.Capabilities.
type capsRow struct {
	In              []domain.Modality      `json:"in"`
	Out             []domain.Modality      `json:"out"`
	ThinkingLevels  []kernel.ThinkingLevel `json:"thinking_levels"`
	ThinkingDefault kernel.ThinkingLevel   `json:"thinking_default"`
	ContextWindow   int                    `json:"context_window"`
	MaxOutput       int                    `json:"max_output"`
}

func encodeCaps(c domain.Capabilities) (string, error) {
	b, err := json.Marshal(capsRow{In: c.Modalities.In, Out: c.Modalities.Out,
		ThinkingLevels: c.Thinking.Levels, ThinkingDefault: c.Thinking.Default,
		ContextWindow: c.Limits.ContextWindow, MaxOutput: c.Limits.MaxOutput})
	return string(b), err
}

func decodeCaps(s string) (domain.Capabilities, error) {
	var r capsRow
	if err := json.Unmarshal([]byte(s), &r); err != nil {
		return domain.Capabilities{}, err
	}
	return domain.Capabilities{
		Modalities: domain.Modalities{In: r.In, Out: r.Out},
		Thinking:   domain.ThinkingSupport{Levels: r.ThinkingLevels, Default: r.ThinkingDefault},
		Limits:     domain.Limits{ContextWindow: r.ContextWindow, MaxOutput: r.MaxOutput},
	}, nil
}

// priorityRow is the stored JSON form of domain.Priority.
type priorityRow struct {
	Enabled bool                `json:"enabled,omitempty"`
	Order   []domain.BindingRef `json:"order,omitempty"`
}

func encodePriority(p domain.Priority) (string, error) {
	b, err := json.Marshal(priorityRow{Enabled: p.Enabled, Order: p.Order})
	return string(b), err
}

const modelCols = `id, owner, name, caps, client_key, context_window, max_output, compaction_threshold, compaction_mode, reference_model, instructions, priority, version, description, user_created`

// loadModel reads the catalog row id matching where and its bindings in
// priority order, in one statement: a model without bindings is one row
// whose binding columns are empty and has = 0.
func loadModel(q query.Q, id domain.ModelID, where string, args ...any) (domain.CatalogModelSnapshot, error) {
	rows, err := q.Query(`SELECT m.id, m.owner, m.name, m.caps, m.client_key, m.context_window, m.max_output, m.compaction_threshold, m.compaction_mode, m.reference_model, m.instructions, m.priority,
		m.version, m.description, m.user_created, CASE WHEN b.model_id IS NULL THEN 0 ELSE 1 END,
		COALESCE(b.channel_id, ''), COALESCE(b.upstream, ''), COALESCE(b.formats, 0)
		FROM (SELECT `+modelCols+` FROM model_catalog WHERE `+where+` LIMIT 1) m
		LEFT JOIN model_bindings b ON b.model_id = m.id ORDER BY b.pos`, args...)
	if err != nil {
		return domain.CatalogModelSnapshot{}, err
	}
	defer rows.Close()
	var (
		s                                                domain.CatalogModelSnapshot
		rowID, rowOwner, caps, prio, mode                string
		window, maxOut, compaction, version, userCreated int64
		found                                            bool
	)
	for rows.Next() {
		var has, fs int64
		var ch, up string
		if err := rows.Scan(&rowID, &rowOwner, &s.Name, &caps, &s.ClientKey, &window, &maxOut, &compaction, &mode, &s.ReferenceModel, &s.Instructions, &prio, &version,
			&s.Description, &userCreated, &has, &ch, &up, &fs); err != nil {
			return s, err
		}
		found = true
		if has == 1 {
			s.Bindings = append(s.Bindings, domain.ModelBinding{Channel: domain.ChannelID(ch), Upstream: up,
				Formats: domain.FormatSet(fs)})
		}
	}
	if err := rows.Err(); err != nil {
		return s, err
	}
	if !found {
		return s, notFound(store.ErrNotFound, "catalog model", id)
	}
	if s.Caps, err = decodeCaps(caps); err != nil {
		return s, err
	}
	s.Caps.Limits.ContextWindow = int(window)
	s.Caps.Limits.MaxOutput = int(maxOut)
	var p priorityRow
	if err := json.Unmarshal([]byte(prio), &p); err != nil {
		return s, err
	}
	s.Priority = domain.Priority{Enabled: p.Enabled, Order: p.Order}
	s.ID, s.Scope, s.Version = domain.ModelID(rowID), scopeOf(rowOwner), int(version)
	s.UserCreated = userCreated != 0
	s.CompactionThreshold = int(compaction)
	s.CompactionMode = domain.CompactionMode(mode)
	return s, nil
}

// loadModels reads every catalog row matching where and its bindings in
// position and binding-priority order, in one statement.
func loadModels(q query.Q, where string, args ...any) ([]domain.CatalogModelSnapshot, error) {
	rows, err := q.Query(`SELECT m.id, m.owner, m.name, m.caps, m.client_key, m.context_window, m.max_output, m.compaction_threshold, m.compaction_mode, m.reference_model, m.instructions, m.priority,
		m.version, m.description, m.user_created, CASE WHEN b.model_id IS NULL THEN 0 ELSE 1 END,
		COALESCE(b.channel_id, ''), COALESCE(b.upstream, ''), COALESCE(b.formats, 0)
		FROM model_catalog m
		LEFT JOIN model_bindings b ON b.model_id = m.id
		WHERE `+where+`
		ORDER BY m.position, m.name, m.id, b.pos`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []domain.CatalogModelSnapshot
	for rows.Next() {
		var (
			rowID, rowOwner, name, caps, key, mode, ref, instr, prio, desc, ch, up string
			window, maxOut, compaction, version, userCreated, has, fs              int64
		)
		if err := rows.Scan(&rowID, &rowOwner, &name, &caps, &key, &window, &maxOut, &compaction, &mode, &ref, &instr, &prio, &version,
			&desc, &userCreated, &has, &ch, &up, &fs); err != nil {
			return nil, err
		}
		if len(out) == 0 || out[len(out)-1].ID != domain.ModelID(rowID) {
			c, err := decodeCaps(caps)
			if err != nil {
				return nil, err
			}
			c.Limits.ContextWindow = int(window)
			c.Limits.MaxOutput = int(maxOut)
			var p priorityRow
			if err := json.Unmarshal([]byte(prio), &p); err != nil {
				return nil, err
			}
			out = append(out, domain.CatalogModelSnapshot{
				ID:                  domain.ModelID(rowID),
				Scope:               scopeOf(rowOwner),
				Name:                name,
				Description:         desc,
				ClientKey:           key,
				CompactionThreshold: int(compaction),
				CompactionMode:      domain.CompactionMode(mode),
				ReferenceModel:      ref,
				Instructions:        instr,
				UserCreated:         userCreated != 0,
				Priority:            domain.Priority{Enabled: p.Enabled, Order: p.Order},
				Caps:                c,
				Version:             int(version),
			})
		}
		if has == 1 {
			cur := &out[len(out)-1]
			cur.Bindings = append(cur.Bindings, domain.ModelBinding{
				Channel: domain.ChannelID(ch), Upstream: up, Formats: domain.FormatSet(fs),
			})
		}
	}
	return out, rows.Err()
}

// insertModel is create-if-absent at the given stored version, after the
// owner's other models; a taken id or client key is a conflict.
func insertModel(tx store.Tx, s domain.CatalogModelSnapshot, version int) error {
	return insertModelRow(tx, s, version, true)
}

// insertModelIfAbsent inserts the model row when neither id nor client_key
// exists yet, ignoring conflicts cleanly for idempotent seeding.
func insertModelIfAbsent(tx store.Tx, s domain.CatalogModelSnapshot, version int) error {
	return insertModelRow(tx, s, version, false)
}

func insertModelRow(tx store.Tx, s domain.CatalogModelSnapshot, version int, failOnConflict bool) error {
	caps, err := encodeCaps(s.Caps)
	if err != nil {
		return err
	}
	prio, err := encodePriority(s.Priority)
	if err != nil {
		return err
	}
	key := s.ClientKey
	if key == "" {
		key = string(s.ID)
	}
	res, err := query.Of(tx).Exec(`INSERT INTO model_catalog (`+modelCols+`, position)
		SELECT ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, COALESCE(MAX(position) + 1, 0) FROM model_catalog WHERE owner = ?
		ON CONFLICT DO NOTHING`,
		string(s.ID), ownerCol(s.Scope), s.Name, caps, key, s.Caps.Limits.ContextWindow, s.Caps.Limits.MaxOutput, s.CompactionThreshold,
		string(s.CompactionMode), s.ReferenceModel, s.Instructions, prio, version, s.Description, boolInt(s.UserCreated), ownerCol(s.Scope))
	if failOnConflict {
		if err := cas(res, err, "catalog model", s.ID); err != nil {
			return err
		}
		return writeBindings(tx, s.ID, s.Bindings)
	}
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil || n == 0 {
		return err
	}
	return writeBindings(tx, s.ID, s.Bindings)
}

// writeBindings replaces the whole list; the index is the priority.
func writeBindings(tx store.Tx, id domain.ModelID, bs []domain.ModelBinding) error {
	if _, err := query.Of(tx).Exec(`DELETE FROM model_bindings WHERE model_id = ?`, string(id)); err != nil {
		return err
	}
	for i, b := range bs {
		if _, err := query.Of(tx).Exec(`INSERT INTO model_bindings (model_id, pos, channel_id, upstream, formats)
			VALUES (?, ?, ?, ?, ?)`, string(id), i, string(b.Channel), b.Upstream, int64(b.Formats)); err != nil {
			return err
		}
	}
	return nil
}
