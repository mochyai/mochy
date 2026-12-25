package sql

import (
	"context"
	"encoding/json"
	"slices"
	"unicode/utf8"

	egressdomain "github.com/mochyai/mochy/internal/egress/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Save inserts at version 0, otherwise compares the version; a Deleted
// channel's row is deleted by version with its bindings, unlinked ids and
// order row. When the channel's formats were set, its model bindings'
// formats are narrowed to them in the same transaction (old
// cascadeBindingFormats). When the channel's key was rotated or cleared,
// its failure observation rows are removed in the same transaction.
func (r *Channels) Save(ctx context.Context, c *domain.Channel) error {
	s := c.Snapshot()
	formatsSet := slices.ContainsFunc(c.Events(), func(e domain.Event) bool {
		_, ok := e.(domain.FormatsSet)
		return ok
	})
	keyRotated := slices.ContainsFunc(c.Events(), func(e domain.Event) bool {
		_, ok := e.(domain.ChannelKeyRotated)
		return ok
	})
	adapterChanged := c.BalanceAdapterDirty()
	err := write(ctx, r.db, func(tx store.Tx) error {
		if err := lockOwner(tx, r.db.Engine(), ownerCol(s.Scope)); err != nil {
			return err
		}
		switch {
		case s.State == domain.StateDeleted:
			res, err := query.Of(tx).Exec(`DELETE FROM model_channels WHERE id = ? AND version = ?`, string(s.ID), s.Version)
			if err := cas(res, err, "channel", s.ID); err != nil {
				return err
			}
			return dropChannelRefs(tx, `channel_id = ?`, string(s.ID))
		case s.Version == 0:
			return insertChannel(tx, s, 1)
		}
		vals, err := channelValues(s)
		if err != nil {
			return err
		}
		args := append(vals[:len(vals)-1], boolInt(adapterChanged), s.BalanceAdapter, s.Version+1, string(s.ID), s.Version)
		res, err := query.Of(tx).Exec(`UPDATE model_channels SET owner = ?, name = ?, base_url = ?, format = ?,
			params = ?, loc_kind = ?, machine_id = ?, key_kind = ?, key_id = ?, key_payload = ?,
			key_hint = ?, state = ?, client_key = ?, formats = ?, inline_images = ?, endpoints = ?, routing_policy = ?,
			balance_adapter = CASE WHEN ? = 1 THEN ? ELSE balance_adapter END, version = ?
			WHERE id = ? AND version = ?`,
			args...)
		if err := cas(res, err, "channel", s.ID); err != nil {
			return err
		}
		if err := writeUnlinked(tx, s); err != nil {
			return err
		}
		if formatsSet {
			if err := narrowBindings(tx, s.ID, s.Formats); err != nil {
				return err
			}
		}
		if keyRotated {
			if err := clearChannelFailures(tx, s.Scope, s.ID); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}
	c.MarkSaved()
	return nil
}

// clearChannelFailures forgets recorded failures for id so a channel whose key
// was rotated or cleared starts fresh instead of staying suspect. substr avoids
// locale-dependent range comparisons across SQLite and PostgreSQL collations.
func clearChannelFailures(tx store.Tx, scope domain.Scope, id domain.ChannelID) error {
	prefix := string(id) + "|"
	n := int64(utf8.RuneCountInString(prefix))
	if scope.IsSystem() {
		_, err := query.Of(tx).Exec(`DELETE FROM model_channel_failures WHERE substr(channel, 1, ?) = ?`, n, prefix)
		return err
	}
	_, err := query.Of(tx).Exec(`DELETE FROM model_channel_failures WHERE owner = ? AND substr(channel, 1, ?) = ?`,
		ownerCol(scope), n, prefix)
	return err
}

// dropChannelRefs removes the bindings and order rows of the channels
// matching where (on channel_id). A stale model save may write such a
// binding back; resolution skips it as missing.
func dropChannelRefs(tx store.Tx, where string, args ...any) error {
	if _, err := query.Of(tx).Exec(`DELETE FROM model_bindings WHERE `+where, args...); err != nil {
		return err
	}
	if _, err := query.Of(tx).Exec(`DELETE FROM model_unlinked WHERE `+where, args...); err != nil {
		return err
	}
	_, err := query.Of(tx).Exec(`DELETE FROM model_channel_order WHERE `+where, args...)
	return err
}

// insertChannel is create-if-absent at the given stored version; a taken
// id or client key is a conflict.
func insertChannel(tx store.Tx, s domain.ChannelSnapshot, version int) error {
	vals, err := channelValues(s)
	if err != nil {
		return err
	}
	res, err := query.Of(tx).Exec(`INSERT INTO model_channels (`+channelCols+`)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		append(append([]any{string(s.ID)}, vals...), version)...)
	if err := cas(res, err, "channel", s.ID); err != nil {
		return err
	}
	return writeUnlinked(tx, s)
}

// channelValues are the columns from owner through balance_adapter, in
// channelCols order without id and version.
func channelValues(s domain.ChannelSnapshot) ([]any, error) {
	params, err := json.Marshal(s.Params)
	if err != nil {
		return nil, err
	}
	formats, err := json.Marshal(s.Formats)
	if err != nil {
		return nil, err
	}
	endpoints, err := encodeEndpoints(s.Endpoints)
	if err != nil {
		return nil, err
	}
	routingPolicy, err := encodeRoutingOverrides(s.Routing)
	if err != nil {
		return nil, err
	}
	key := s.ClientKey
	if key == "" {
		key = string(s.ID)
	}
	return []any{ownerCol(s.Scope), s.Name, s.BaseURL, string(s.Format), string(params),
		string(s.Location.Kind), string(s.Location.Machine), string(s.Cred.Ref.Kind), s.Cred.Ref.KeyID,
		s.Cred.Ref.Payload, s.Cred.Hint, string(s.State), key, string(formats), boolInt(s.InlineImages), endpoints, routingPolicy, s.BalanceAdapter}, nil
}

func boolInt(b bool) int64 {
	if b {
		return 1
	}
	return 0
}

type scanner interface{ Scan(dest ...any) error }

func scanChannel(sc scanner) (domain.ChannelSnapshot, error) {
	var (
		s                                              domain.ChannelSnapshot
		id, owner, format, params, locKind, mach       string
		keyKind, state, formats, endpoints, routingRaw string
		version, inline                                int64
	)
	err := sc.Scan(&id, &owner, &s.Name, &s.BaseURL, &format, &params, &locKind, &mach,
		&keyKind, &s.Cred.Ref.KeyID, &s.Cred.Ref.Payload, &s.Cred.Hint, &state,
		&s.ClientKey, &formats, &inline, &endpoints, &routingRaw, &s.BalanceAdapter, &version)
	if err != nil {
		return s, err
	}
	if s.Endpoints, err = decodeEndpoints(endpoints); err != nil {
		return s, err
	}
	if s.Routing, err = decodeRoutingOverrides(routingRaw); err != nil {
		return s, err
	}
	if err := json.Unmarshal([]byte(params), &s.Params); err != nil {
		return s, err
	}
	if err := json.Unmarshal([]byte(formats), &s.Formats); err != nil {
		return s, err
	}
	s.ID, s.Scope, s.Format = domain.ChannelID(id), scopeOf(owner), domain.Format(format)
	s.InlineImages = inline != 0
	s.Location = domain.Location{Kind: egressdomain.Location(locKind), Machine: kernel.MachineID(mach)}
	s.Cred.Ref.Kind, s.State, s.Version = domain.RefKind(keyKind), domain.ChannelState(state), int(version)
	return s, nil
}
