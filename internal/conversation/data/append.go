package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// convNodeBatchSize keeps multi-row INSERT INTO conv_nodes well below
// SQLite's bind parameter limit (6 params per row -> max 600 params).
const convNodeBatchSize = 100

type pendingNode struct {
	id     kernel.NodeID
	branch kernel.BranchID
	seq    kernel.Seq
	closed bool
	no     int64
	role   wire.Role
}

// Append moves the branch row from expected to next first, so a deleted
// branch or a lost race is told apart before the log is touched; then the
// writer's lease joins the Tx's fence set, the log is appended under it,
// and the node index is written in batched form (allocating conv_node_seq
// numbers in the same CTE on PostgreSQL when nodes arrive unnumbered).
func (r branches) Append(ctx context.Context, b kernel.BranchID, expected kernel.Seq, lease *kernel.LeaseRef, next domain.WriteView, cs []wire.Committed) ([]int64, error) {
	tx, err := r.writeTx()
	if err != nil {
		return nil, err
	}
	var (
		nodes          []pendingNode
		numbered, zero int
	)
	for _, c := range cs {
		n, ok := c.Entry.(wire.Node)
		if !ok {
			continue
		}
		if c.No == 0 {
			zero++
		} else {
			numbered++
		}
		nodes = append(nodes, pendingNode{
			id: n.ID, branch: c.Ref.Branch, seq: c.Ref.Seq,
			closed: c.Closed, no: c.No, role: n.Role,
		})
	}
	if numbered > 0 && zero > 0 {
		return nil, errors.New("conversation/sqlstore: mixed numbered and unnumbered nodes in append batch")
	}
	needAlloc := zero > 0

	view, err := encodeView(next)
	if err != nil {
		return nil, err
	}
	res, err := query.Of(tx).Exec("UPDATE conv_branches SET head = ?, leaf = ?, view = ? WHERE id = ? AND head = ? AND deleted = ?",
		next.Head, next.Leaf, view, b, expected, false)
	if err != nil {
		return nil, err
	}
	if err := onlyRow(res, errMissed); errors.Is(err, errMissed) {
		return nil, r.missed(ctx, b)
	} else if err != nil {
		return nil, err
	}
	evs := make([]store.Event, len(cs))
	for i, c := range cs {
		if evs[i], err = encodeEntry(c.Entry); err != nil {
			return nil, err
		}
		evs[i].At = c.At
	}
	logs := r.db.Logs()
	if lease != nil {
		if err := r.db.Leases().Check(tx, *lease); err != nil {
			return nil, lostVerdict(tx, logs, logTable, string(b), *lease, err)
		}
	}
	if err := logs.Append(tx, logTable, []store.AppendItem{{Key: string(b), ExpectedSeq: expected, Events: evs}})[0].Err; err != nil {
		return nil, err
	}
	if len(nodes) == 0 {
		return nil, nil
	}
	if r.db.Engine() == store.EnginePG && needAlloc {
		return r.insertNodesAllocPG(tx, nodes)
	}
	var assigned []int64
	if needAlloc {
		assigned, err = r.NextNos(ctx, len(nodes))
		if err != nil {
			return nil, err
		}
		for i := range nodes {
			nodes[i].no = assigned[i]
		}
	}
	if err := r.insertNodesBatch(tx, nodes); err != nil {
		return nil, err
	}
	return assigned, nil
}

// insertNodesAllocPG allocates conv_node_seq numbers and inserts each chunk of
// conv_nodes in a single writable CTE, preserving strict sequence order.
func (r branches) insertNodesAllocPG(tx store.Tx, nodes []pendingNode) ([]int64, error) {
	q := query.Of(tx)
	assigned := make([]int64, 0, len(nodes))
	for start := 0; start < len(nodes); start += convNodeBatchSize {
		chunk := nodes[start:min(start+convNodeBatchSize, len(nodes))]
		var b strings.Builder
		b.WriteString("WITH nums AS MATERIALIZED (" +
			"SELECT row_number() OVER (ORDER BY num) AS ord, num FROM (" +
			"SELECT nextval('conv_node_seq') AS num FROM generate_series(1, CAST(? AS integer))" +
			") s), ins AS (" +
			"INSERT INTO conv_nodes (id, branch, seq, closed, num, role) " +
			"SELECT v.id, v.branch, v.seq, v.closed, nums.num, v.role " +
			"FROM nums JOIN (VALUES ")
		args := make([]any, 0, 1+6*len(chunk))
		args = append(args, int64(len(chunk)))
		for i, n := range chunk {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("(CAST(? AS bigint), CAST(? AS text), CAST(? AS text), CAST(? AS bigint), CAST(? AS boolean), CAST(? AS text))")
			args = append(args, int64(i+1), n.id, n.branch, n.seq, n.closed, n.role)
		}
		b.WriteString(") AS v(ord, id, branch, seq, closed, role) ON v.ord = nums.ord RETURNING seq, num) " +
			"SELECT seq, num FROM ins ORDER BY seq")
		rs, err := q.Query(b.String(), args...)
		if err != nil {
			return nil, err
		}
		for rs.Next() {
			var seq kernel.Seq
			var num int64
			if err := rs.Scan(&seq, &num); err != nil {
				rs.Close()
				return nil, err
			}
			assigned = append(assigned, num)
		}
		if err := rs.Err(); err != nil {
			rs.Close()
			return nil, err
		}
		if err := rs.Close(); err != nil {
			return nil, err
		}
	}
	return assigned, nil
}

func (r branches) insertNodesBatch(tx store.Tx, nodes []pendingNode) error {
	q := query.Of(tx)
	for start := 0; start < len(nodes); start += convNodeBatchSize {
		chunk := nodes[start:min(start+convNodeBatchSize, len(nodes))]
		var b strings.Builder
		b.WriteString("INSERT INTO conv_nodes (id, branch, seq, closed, num, role) VALUES ")
		args := make([]any, 0, 6*len(chunk))
		for i, n := range chunk {
			if i > 0 {
				b.WriteString(", ")
			}
			b.WriteString("(?, ?, ?, ?, ?, ?)")
			args = append(args, n.id, n.branch, n.seq, n.closed, n.no, n.role)
		}
		if _, err := q.Exec(b.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

// errMissed marks a conditional update that matched no row.
var errMissed = errors.New("conversation/sqlstore: no row matched")

// missed rereads a row a conditional update did not match.
func (r branches) missed(ctx context.Context, b kernel.BranchID) error {
	v, err := r.WriteView(ctx, b)
	if err != nil {
		return err
	}
	if v.Deleted {
		return domain.ErrBranchDeleted
	}
	return domain.ErrSeqConflict
}

// ReadRange reads seqs from..to inclusive; a missing stream reads empty.
func (r branches) ReadRange(_ context.Context, b kernel.BranchID, from, to kernel.Seq) ([]wire.RawEntry, error) {
	from = max(from, 1)
	if to < from {
		return nil, nil
	}
	var out []wire.RawEntry
	for rec, err := range r.db.Logs().Range(r.h, logTable, string(b), from-1, to) {
		if err != nil {
			return nil, err
		}
		out = append(out, wire.RawEntry{Type: wire.EntryType{Kind: rec.Type, Version: rec.Ver}, Body: json.RawMessage(rec.Data)})
	}
	return out, nil
}

func encodeEntry(e wire.Entry) (store.Event, error) {
	raw, err := wire.Encode(e)
	if err != nil {
		return store.Event{}, err
	}
	return store.Event{Type: raw.Type.Kind, Ver: raw.Type.Version, Data: raw.Body}, nil
}

// MarkDeleted fails with ErrForkRace when a fork moved child_epoch since
// ifEpoch was read.
func (r branches) MarkDeleted(ctx context.Context, b kernel.BranchID, ifEpoch int64, at time.Time) error {
	tx, err := r.writeTx()
	if err != nil {
		return err
	}
	res, err := query.Of(tx).Exec("UPDATE conv_branches SET deleted = ?, deleted_at = ?, purge_at = ? WHERE id = ? AND child_epoch = ?",
		true, at, domain.PurgeDue(at), b, ifEpoch)
	if err != nil {
		return err
	}
	if err := onlyRow(res, errMissed); !errors.Is(err, errMissed) {
		if err != nil {
			return err
		}
		_, err = query.Of(tx).Exec("DELETE FROM branch_episodes WHERE branch_id = ?", b)
		return err
	}
	if _, err := r.WriteView(ctx, b); err != nil {
		return err
	}
	return app.ErrForkRace
}

// lostVerdict names why lease failed its Check before an append to key, as
// the per-append fence did: a missing stream, then a stream of another
// fence key (ErrFenceMismatch), else the Check's own error. It reads the
// head only on this failure path.
func lostVerdict(tx store.Tx, logs store.Logs, table, key string, lease kernel.LeaseRef, checked error) error {
	_, fk, err := logs.Head(tx, table, key)
	switch {
	case err != nil:
		return err
	case fk != lease.Key:
		return fmt.Errorf("%w: stream fenced by %q, ref of %q", store.ErrFenceMismatch, fk, lease.Key)
	}
	return checked
}
