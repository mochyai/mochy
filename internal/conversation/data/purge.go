package data

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// purges implements app.PurgeRepo on the Repos Tx.
type purges struct{ *repos }

var _ app.PurgeRepo = purges{}

func (r *repos) Purges() app.PurgeRepo { return purges{r} }

func (r purges) Due(_ context.Context, now time.Time, limit int) ([]app.DueTree, error) {
	rs, err := r.q.Query(`SELECT b.tree, t.owner, t.deleted_at IS NOT NULL FROM conv_branches b
		JOIN conv_trees t ON t.id = b.tree
		WHERE b.purge_at IS NOT NULL AND b.purge_at <= ? GROUP BY b.tree, t.owner, t.deleted_at ORDER BY b.tree LIMIT ?`, now, limit)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []app.DueTree
	for rs.Next() {
		var d app.DueTree
		if err := rs.Scan(&d.Tree, &d.Owner, &d.Deleted); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rs.Err()
}

// LockTree acquires the same conv_trees row lock as Trees().LockOf so
// PurgeDeletedIn and DeleteBranchIn serialize on the tree and observe fresh
// tree deletion state.
func (r purges) LockTree(_ context.Context, t kernel.TreeID) (bool, bool, error) {
	lock := query.Pick(r.db.Engine(), " FOR UPDATE", "")
	var deleted bool
	err := r.q.QueryRow("SELECT deleted_at IS NOT NULL FROM conv_trees WHERE id = ?"+lock, t).Scan(&deleted)
	if errors.Is(err, store.ErrNotFound) {
		return false, false, nil
	}
	return err == nil, deleted, err
}

// Cut deletes from the top, so what stays is always a prefix of the log
// with the heads at its end. It returns the exact purged nodes and any tool
// snapshot hashes referenced by the cut entries in the same Tx.
func (r purges) Cut(_ context.Context, b kernel.BranchID, keep kernel.Seq, n int) (int, kernel.Seq, []app.PurgedNode, []string, error) {
	tx, err := r.writeTx()
	if err != nil {
		return 0, 0, nil, nil, err
	}
	q := query.Of(tx)
	var head kernel.Seq
	var owner kernel.OwnerID
	if err := q.QueryRow(`SELECT b.head, t.owner FROM conv_branches b JOIN conv_trees t ON t.id = b.tree WHERE b.id = ?`, b).Scan(&head, &owner); err != nil {
		return 0, 0, nil, nil, err
	}
	floor := max(keep, head-kernel.Seq(n))
	if floor >= head {
		return 0, head, nil, nil, nil
	}
	var purgedNodes []app.PurgedNode
	rows, err := q.Query(`SELECT id FROM conv_nodes WHERE branch = ? AND seq > ?`, b, floor)
	if err != nil {
		return 0, 0, nil, nil, err
	}
	for rows.Next() {
		var nid kernel.NodeID
		if err := rows.Scan(&nid); err != nil {
			rows.Close()
			return 0, 0, nil, nil, err
		}
		purgedNodes = append(purgedNodes, app.PurgedNode{Owner: owner, BranchID: b, NodeID: nid})
	}
	if err := rows.Close(); err != nil {
		return 0, 0, nil, nil, err
	}
	snapHashes, err := r.cutSnapshotHashes(q, b, floor)
	if err != nil {
		return 0, 0, nil, nil, err
	}
	res, err := q.Exec("DELETE FROM "+logTable+" WHERE key = ? AND seq > ?", b, floor)
	if err != nil {
		return 0, 0, nil, nil, err
	}
	cut, err := res.RowsAffected()
	if err != nil {
		return 0, 0, nil, nil, err
	}
	if _, err := q.Exec("DELETE FROM conv_nodes WHERE branch = ? AND seq > ?", b, floor); err != nil {
		return 0, 0, nil, nil, err
	}
	if _, err := q.Exec("UPDATE conv_branches SET head = ? WHERE id = ?", floor, b); err != nil {
		return 0, 0, nil, nil, err
	}
	if _, err := q.Exec("UPDATE "+logTable+"_heads SET head = ? WHERE key = ?", floor, b); err != nil {
		return 0, 0, nil, nil, err
	}
	return int(cut), floor, purgedNodes, snapHashes, nil
}

func (r purges) cutSnapshotHashes(q query.Q, b kernel.BranchID, floor kernel.Seq) ([]string, error) {
	rows, err := q.Query(
		`SELECT type, ver, data FROM `+logTable+` WHERE key = ? AND seq > ? AND type IN (?, ?, ?)`,
		b, floor, wire.KindContextEpoch, wire.KindContextDelta, wire.KindNode,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	seen := map[string]struct{}{}
	for rows.Next() {
		var (
			kind string
			ver  int
			data []byte
		)
		if err := rows.Scan(&kind, &ver, &data); err != nil {
			return nil, err
		}
		if kind == wire.KindNode && !bytes.Contains(data, []byte(`"context_epoch"`)) && !bytes.Contains(data, []byte(`"context_delta"`)) {
			continue
		}
		e, err := wire.Upcast(wire.RawEntry{
			Type: wire.EntryType{Kind: kind, Version: ver},
			Body: json.RawMessage(data),
		})
		if err != nil {
			continue
		}
		if ep, ok := wire.ContextEpochOf(e); ok {
			for _, ref := range ep.Tools {
				if ref.Hash != "" {
					seen[ref.Hash] = struct{}{}
				}
			}
		}
		if d, ok := wire.ContextDeltaOf(e); ok {
			for _, ref := range d.AddTools {
				if ref.Hash != "" {
					seen[ref.Hash] = struct{}{}
				}
			}
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(seen) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(seen))
	for h := range seen {
		out = append(out, h)
	}
	slices.Sort(out)
	return out, nil
}

func (r purges) Drop(ctx context.Context, t kernel.TreeID, bs []kernel.BranchID) error {
	if len(bs) == 0 {
		return nil
	}
	tx, err := r.writeTx()
	if err != nil {
		return err
	}
	in := "(?" + strings.Repeat(", ?", len(bs)-1) + ")"
	args := make([]any, len(bs))
	for i, b := range bs {
		args[i] = b
	}
	q := query.Of(tx)
	for _, s := range []string{
		"DELETE FROM " + logTable + " WHERE key IN " + in,
		"DELETE FROM " + logTable + "_heads WHERE key IN " + in,
		"DELETE FROM conv_nodes WHERE branch IN " + in,
		"DELETE FROM conv_metas WHERE branch IN " + in,
		"DELETE FROM branch_episodes WHERE branch_id IN " + in,
		"DELETE FROM conv_branches WHERE id IN " + in,
	} {
		if _, err := q.Exec(s, args...); err != nil {
			return err
		}
	}
	if _, err := q.Exec("DELETE FROM conv_imports WHERE tree = ? AND branch IN "+in, append([]any{t}, args...)...); err != nil {
		return err
	}
	// A writer key still held stays: its holder's next append finds no
	// branch row, as after the delete it found a deleted one.
	for _, b := range bs {
		if err := r.db.Leases().Forget(tx, kernel.WriterKey(b)); err != nil && !errors.Is(err, store.ErrLeaseHeld) {
			return err
		}
	}
	return nil
}

func (r purges) DropTree(_ context.Context, t kernel.TreeID) error {
	tx, err := r.writeTx()
	if err != nil {
		return err
	}
	if _, err := query.Of(tx).Exec("DELETE FROM conv_imports WHERE tree = ?", t); err != nil {
		return err
	}
	_, err = query.Of(tx).Exec("DELETE FROM conv_trees WHERE id = ?", t)
	return err
}

func (r purges) Schedule(_ context.Context, ts []domain.PurgeTime) error {
	tx, err := r.writeTx()
	if err != nil {
		return err
	}
	for _, p := range ts {
		if _, err := query.Of(tx).Exec("UPDATE conv_branches SET deleted_at = ?, purge_at = ? WHERE id = ?",
			timeOrNil(p.DeletedAt), timeOrNil(p.PurgeAt), p.Branch); err != nil {
			return err
		}
	}
	return nil
}

// PurgeUnusedSnapshots deletes candidate conv_tool_snapshots rows older than
// olderThan that are no longer referenced by any remaining conv_log entry, and
// evicts deleted hashes from the local snapshotCache on commit.
//
// It first filters and row-locks only rows in conv_tool_snapshots that satisfy
// created_at <= olderThan (so recently used or missing hashes incur zero
// conv_log scans, while concurrent Put row locks still serialize on PG), then
// checks eligible hashes in single-pass chunks over conv_log.
func (r purges) PurgeUnusedSnapshots(_ context.Context, hashes []string, olderThan time.Time) (int, error) {
	if len(hashes) == 0 {
		return 0, nil
	}
	tx, err := r.writeTx()
	if err != nil {
		return 0, err
	}
	sorted := slices.Clone(hashes)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)
	q := query.Of(tx)
	lockSuffix := query.Pick(r.db.Engine(), " FOR NO KEY UPDATE", "")
	eligible := make([]string, 0, len(sorted))
	for _, h := range sorted {
		if h == "" {
			continue
		}
		var found string
		err := q.QueryRow(
			`SELECT hash FROM conv_tool_snapshots WHERE hash = ? AND created_at <= ?`+lockSuffix,
			h, olderThan,
		).Scan(&found)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return 0, err
		}
		eligible = append(eligible, found)
	}
	if len(eligible) == 0 {
		return 0, nil
	}

	matchExpr := query.Pick(
		r.db.Engine(),
		`position(convert_to(?, 'UTF8') in data) > 0`,
		`instr(CAST(data AS TEXT), ?) > 0`,
	)
	const chunkSize = 16
	var deleted []string
	for start := 0; start < len(eligible); start += chunkSize {
		chunk := eligible[start:min(start+chunkSize, len(eligible))]
		selectCols := make([]string, len(chunk))
		whereOr := make([]string, len(chunk))
		args := make([]any, 0, 2*len(chunk)+3)
		for i, h := range chunk {
			selectCols[i] = `COALESCE(MAX(CASE WHEN ` + matchExpr + ` THEN 1 ELSE 0 END), 0)`
			args = append(args, h)
		}
		args = append(args, wire.KindContextEpoch, wire.KindContextDelta, wire.KindNode)
		for i, h := range chunk {
			whereOr[i] = matchExpr
			args = append(args, h)
		}
		checkSQL := `SELECT ` + strings.Join(selectCols, ", ") +
			` FROM ` + logTable +
			` WHERE type IN (?, ?, ?) AND (` + strings.Join(whereOr, " OR ") + `)`
		refs := make([]int64, len(chunk))
		dests := make([]any, len(chunk))
		for i := range refs {
			dests[i] = &refs[i]
		}
		if err := q.QueryRow(checkSQL, args...).Scan(dests...); err != nil {
			return 0, err
		}
		for i, h := range chunk {
			if refs[i] != 0 {
				continue
			}
			res, err := q.Exec(`DELETE FROM conv_tool_snapshots WHERE hash = ? AND created_at <= ?`, h, olderThan)
			if err != nil {
				return 0, err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return 0, err
			}
			if n > 0 {
				deleted = append(deleted, h)
			}
		}
	}
	if len(deleted) > 0 {
		cache := r.snaps
		tx.OnCommit(func() {
			cache.evict(deleted)
		})
	}
	return len(deleted), nil
}
