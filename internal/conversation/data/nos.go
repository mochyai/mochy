package data

import (
	"context"
	"errors"

	"github.com/mochyai/mochy/internal/conversation/app"
	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// NextNos allocates n message numbers: from the conv_node_seq sequence on
// PG, which no writer waits on, and from the one conv_node_seq row on
// SQLite, which has one writer anyway.
func (r branches) NextNos(_ context.Context, n int) ([]int64, error) {
	tx, err := r.writeTx()
	if err != nil {
		return nil, err
	}
	if r.db.Engine() == store.EngineSQLite {
		var last int64
		if err := query.Of(tx).QueryRow("UPDATE conv_node_seq SET last = last + ? WHERE id = 1 RETURNING last", int64(n)).Scan(&last); err != nil {
			return nil, err
		}
		out := make([]int64, n)
		for i := range out {
			out[i] = last - int64(n) + int64(i) + 1
		}
		return out, nil
	}
	rs, err := query.Of(tx).Query("SELECT nextval('conv_node_seq') FROM generate_series(1, CAST(? AS integer)) ORDER BY 1", int64(n))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := make([]int64, 0, n)
	for rs.Next() {
		var no int64
		if err := rs.Scan(&no); err != nil {
			return nil, err
		}
		out = append(out, no)
	}
	return out, rs.Err()
}

const pointCols = "SELECT id, branch, seq, num, closed FROM conv_nodes WHERE "

func (r branches) Point(_ context.Context, n kernel.NodeID) (app.NodePoint, error) {
	return scanPoint(r.q.QueryRow(pointCols+"id = ?", n))
}

func (r branches) PointByNo(_ context.Context, no int64) (app.NodePoint, error) {
	return scanPoint(r.q.QueryRow(pointCols+"num = ?", no))
}

// LastNodeAt reads b's last indexed node at or before upTo.
func (r branches) LastNodeAt(_ context.Context, b kernel.BranchID, upTo kernel.Seq) (kernel.Seq, int64, bool, error) {
	var (
		seq kernel.Seq
		no  int64
	)
	err := r.q.QueryRow("SELECT seq, num FROM conv_nodes WHERE branch = ? AND seq <= ? ORDER BY seq DESC LIMIT 1", b, upTo).Scan(&seq, &no)
	if errors.Is(err, store.ErrNotFound) {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	return seq, no, true, nil
}

func scanPoint(row query.Row) (app.NodePoint, error) {
	var p app.NodePoint
	err := row.Scan(&p.ID, &p.Ref.Branch, &p.Ref.Seq, &p.No, &p.Closed)
	if errors.Is(err, store.ErrNotFound) {
		return app.NodePoint{}, domain.ErrForkPointInvalid
	}
	return p, err
}

// ReadLog reads b's log rows with each node's number in one query.
func (r branches) ReadLog(_ context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	from = max(from, 1)
	if to < from {
		return nil, nil
	}
	rs, err := r.q.Query("SELECT l.seq, l.type, l.ver, l.data, l.at, n.num FROM conv_log l "+
		"LEFT JOIN conv_nodes n ON n.branch = l.key AND n.seq = l.seq "+
		"WHERE l.key = ? AND l.seq >= ? AND l.seq <= ? ORDER BY l.seq", b, from, to)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []domain.LogEntry
	for rs.Next() {
		var e domain.LogEntry
		var data []byte
		var no *int64
		if err := rs.Scan(&e.Seq, &e.Raw.Type.Kind, &e.Raw.Type.Version, &data, &e.At, &no); err != nil {
			return nil, err
		}
		e.Raw.Body, e.No = data, deref(no)
		out = append(out, e)
	}
	return out, rs.Err()
}

// NodeIndex reads the tree's node index rows; no log row is touched.
func (r branches) NodeIndex(_ context.Context, t kernel.TreeID) ([]domain.IndexNode, error) {
	rs, err := r.q.Query("SELECT n.branch, n.seq, n.num, n.role FROM conv_nodes n "+
		"JOIN conv_branches b ON b.id = n.branch WHERE b.tree = ?", t)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []domain.IndexNode
	for rs.Next() {
		var n domain.IndexNode
		if err := rs.Scan(&n.Ref.Branch, &n.Ref.Seq, &n.No, &n.Role); err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	return out, rs.Err()
}
