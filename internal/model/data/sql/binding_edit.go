package sql

import (
	"context"
	"encoding/json"

	"github.com/mochyai/mochy/internal/kernel"
	app "github.com/mochyai/mochy/internal/model/app/control"
	"github.com/mochyai/mochy/internal/model/domain"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// ReplaceBinding serializes edits on the channel before taking model
// locks. Only the aggregates owning either side advance their versions.
func (r *Settings) ReplaceBinding(ctx context.Context, owner kernel.OwnerID, edit app.BindingEdit) error {
	return write(ctx, r.db, func(tx store.Tx) error {
		q := query.Of(tx)
		lock := query.Pick(r.db.Engine(), " FOR UPDATE", "")
		if err := checkChannelFormats(q, domain.OwnerScope(owner), edit.Channel, edit.Formats, lock); err != nil {
			return err
		}
		a, b := edit.From, edit.To
		if a.Model > b.Model {
			a, b = b, a
		}
		if err := advanceBindingOwner(q, owner, edit, a); err != nil {
			return err
		}
		if a.Model != b.Model {
			if err := advanceBindingOwner(q, owner, edit, b); err != nil {
				return err
			}
		}
		return writeBindingEdit(q, edit)
	})
}

func advanceBindingOwner(q query.Q, owner kernel.OwnerID, edit app.BindingEdit, side app.BindingSide) error {
	if side.Model == "" {
		res, err := q.Exec(`UPDATE model_channels SET version = version + 1 WHERE id = ? AND version = ?`, string(edit.Channel), side.Version)
		return cas(res, err, "channel", edit.Channel)
	}
	if edit.From.Model != edit.To.Model {
		res, err := q.Exec(`UPDATE model_catalog SET version = version + 1 WHERE id = ? AND owner = ? AND version = ?`, string(side.Model), string(owner), side.Version)
		return cas(res, err, "catalog model", side.Model)
	}
	var raw string
	if err := q.QueryRow(`SELECT priority FROM model_catalog WHERE id = ? AND owner = ?`, string(side.Model), string(owner)).Scan(&raw); err != nil {
		return notFound(err, "catalog model", side.Model)
	}
	var row priorityRow
	if err := json.Unmarshal([]byte(raw), &row); err != nil {
		return err
	}
	p := domain.Priority{Enabled: row.Enabled, Order: row.Order}
	p.RenameBinding(domain.BindingRef{Channel: edit.Channel, Upstream: side.Upstream}, edit.To.Upstream)
	priority, err := encodePriority(p)
	if err != nil {
		return err
	}
	res, err := q.Exec(`UPDATE model_catalog SET priority = ?, version = version + 1 WHERE id = ? AND owner = ? AND version = ?`, priority, string(side.Model), string(owner), side.Version)
	return cas(res, err, "catalog model", side.Model)
}

func writeBindingEdit(q query.Q, edit app.BindingEdit) error {
	from, to, ch, fs := edit.From, edit.To, string(edit.Channel), int64(edit.Formats)
	// When only the link changes the source itself occupies the ID.
	var occupied int64
	if err := q.QueryRow(`SELECT (SELECT count(*) FROM model_bindings WHERE channel_id = ? AND upstream = ?) +
		(SELECT count(*) FROM model_unlinked WHERE channel_id = ? AND upstream = ?)`, ch, to.Upstream, ch, to.Upstream).Scan(&occupied); err != nil {
		return err
	}
	if from.Upstream == to.Upstream {
		occupied--
	}
	if occupied > 0 {
		return domain.ErrDuplicateBinding
	}
	var res query.Result
	var err error
	switch {
	case from.Model == to.Model && from.Model != "":
		res, err = q.Exec(`UPDATE model_bindings SET upstream = ?, formats = ? WHERE model_id = ? AND channel_id = ? AND upstream = ?`, to.Upstream, fs, string(from.Model), ch, from.Upstream)
	case from.Model == to.Model:
		res, err = q.Exec(`UPDATE model_unlinked SET upstream = ?, formats = ? WHERE channel_id = ? AND upstream = ?`, to.Upstream, fs, ch, from.Upstream)
	case from.Model == "":
		res, err = q.Exec(`DELETE FROM model_unlinked WHERE channel_id = ? AND upstream = ?`, ch, from.Upstream)
	default:
		res, err = q.Exec(`DELETE FROM model_bindings WHERE model_id = ? AND channel_id = ? AND upstream = ?`, string(from.Model), ch, from.Upstream)
	}
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return domain.ErrBindingNotFound
	}
	if from.Model == to.Model {
		return nil
	}
	if to.Model == "" {
		_, err = q.Exec(`INSERT INTO model_unlinked(channel_id,upstream,formats) VALUES (?,?,?)`, ch, to.Upstream, fs)
	} else {
		_, err = q.Exec(`INSERT INTO model_bindings(model_id,pos,channel_id,upstream,formats)
			VALUES (?,(SELECT COALESCE(MAX(pos),-1)+1 FROM model_bindings WHERE model_id = ?),?,?,?)`, string(to.Model), string(to.Model), ch, to.Upstream, fs)
	}
	return err
}
