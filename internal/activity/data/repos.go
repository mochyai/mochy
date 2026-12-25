package data

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/mochyai/mochy/internal/activity/app"
	"github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// conflict maps the store's CAS failure to the domain's.
func conflict(err error) error {
	if errors.Is(err, store.ErrVersionConflict) {
		return fmt.Errorf("%w: %w", domain.ErrVersionConflict, err)
	}
	return err
}

type entries struct{ q query.Q }

func (r entries) Get(_ context.Context, b kernel.BranchID) (domain.Entry, bool, error) {
	var c entryCols
	err := r.q.QueryRow(entryOnlySelect+` WHERE branch = ?`, string(b)).Scan(c.entryDest()...)
	if errors.Is(err, store.ErrNotFound) {
		return domain.Entry{}, false, nil
	}
	if err != nil {
		return domain.Entry{}, false, fmt.Errorf("activity: entry %s: %w", b, err)
	}
	e, err := c.entry()
	return e, err == nil, err
}

func (r entries) ListByTree(_ context.Context, t kernel.TreeID) ([]domain.Entry, error) {
	rows, err := r.q.Query(entryOnlySelect+` WHERE tree = ? ORDER BY branch`, string(t))
	if err != nil {
		return nil, fmt.Errorf("activity: entries: %w", err)
	}
	defer rows.Close()
	var out []domain.Entry
	for rows.Next() {
		var c entryCols
		if err := rows.Scan(c.entryDest()...); err != nil {
			return nil, err
		}
		e, err := c.entry()
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (r entries) Put(_ context.Context, e domain.Entry) error {
	body, err := encodeEntry(e)
	if err != nil {
		return err
	}
	_, err = r.q.Exec(`INSERT INTO activity_entries (branch, owner, tree, listed, title, preview, body)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (branch) DO UPDATE SET listed = excluded.listed,
			title = excluded.title, preview = excluded.preview, body = excluded.body`,
		string(e.Branch), string(e.Owner), string(e.Tree), e.Listed, e.Title, e.Preview.Text, body)
	return err
}

// entryBatchSize keeps multi-row VALUES / IN lists well below SQLite's bind
// parameter limit (7 params per PutMany row -> max 700 params per statement).
const entryBatchSize = 100

func (r entries) PutMany(ctx context.Context, es []domain.Entry) error {
	if len(es) == 1 {
		return r.Put(ctx, es[0])
	}
	for start := 0; start < len(es); start += entryBatchSize {
		chunk := es[start:min(start+entryBatchSize, len(es))]
		var b strings.Builder
		b.WriteString(`INSERT INTO activity_entries (branch, owner, tree, listed, title, preview, body) VALUES `)
		args := make([]any, 0, len(chunk)*7)
		for i, e := range chunk {
			body, err := encodeEntry(e)
			if err != nil {
				return err
			}
			if i > 0 {
				b.WriteString(`, `)
			}
			b.WriteString(`(?, ?, ?, ?, ?, ?, ?)`)
			args = append(args, string(e.Branch), string(e.Owner), string(e.Tree), e.Listed, e.Title, e.Preview.Text, body)
		}
		b.WriteString(` ON CONFLICT (branch) DO UPDATE SET listed = excluded.listed,
			title = excluded.title, preview = excluded.preview, body = excluded.body`)
		if _, err := r.q.Exec(b.String(), args...); err != nil {
			return err
		}
	}
	return nil
}

func (r entries) Remove(_ context.Context, o kernel.OwnerID, b kernel.BranchID) error {
	if _, err := r.q.Exec(`DELETE FROM activity_entries WHERE branch = ?`, string(b)); err != nil {
		return err
	}
	_, err := r.q.Exec(`DELETE FROM activity_receipts WHERE owner = ? AND branch = ?`, string(o), string(b))
	return err
}

func (r entries) RemoveMany(ctx context.Context, o kernel.OwnerID, bs []kernel.BranchID) error {
	if len(bs) == 1 {
		return r.Remove(ctx, o, bs[0])
	}
	for start := 0; start < len(bs); start += entryBatchSize {
		chunk := bs[start:min(start+entryBatchSize, len(bs))]
		m := marks(len(chunk))
		bArgs := make([]any, len(chunk))
		for i, br := range chunk {
			bArgs[i] = string(br)
		}
		if _, err := r.q.Exec(`DELETE FROM activity_entries WHERE branch IN (`+m+`)`, bArgs...); err != nil {
			return err
		}
		rArgs := make([]any, 0, len(chunk)+1)
		rArgs = append(rArgs, string(o))
		rArgs = append(rArgs, bArgs...)
		if _, err := r.q.Exec(`DELETE FROM activity_receipts WHERE owner = ? AND branch IN (`+m+`)`, rArgs...); err != nil {
			return err
		}
	}
	return nil
}

type receipts struct{ q query.Q }

func (r receipts) Get(_ context.Context, o kernel.OwnerID, b kernel.BranchID) (domain.ReadReceipt, app.Rev, error) {
	var (
		readSeq, rev int64
		manual       bool
	)
	err := r.q.QueryRow(`SELECT read_seq, manual_unread, rev FROM activity_receipts WHERE owner = ? AND branch = ?`,
		string(o), string(b)).Scan(&readSeq, &manual, &rev)
	if errors.Is(err, store.ErrNotFound) {
		return domain.NewReadReceipt(o, b), 0, nil
	}
	if err != nil {
		return domain.ReadReceipt{}, 0, fmt.Errorf("activity: receipt %s: %w", b, err)
	}
	rc, err := domain.RestoreReadReceipt(domain.ReceiptSnapshot{Owner: o, Branch: b, ReadSeq: kernel.Seq(readSeq), ManualUnread: manual})
	return rc, app.Rev(rev), err
}

func (r receipts) Save(_ context.Context, rc domain.ReadReceipt, expected app.Rev) error {
	s := rc.Snapshot()
	var (
		res query.Result
		err error
	)
	if expected == 0 {
		res, err = r.q.Exec(`INSERT INTO activity_receipts (owner, branch, read_seq, manual_unread, rev)
			VALUES (?, ?, ?, ?, 1) ON CONFLICT DO NOTHING`, string(s.Owner), string(s.Branch), int64(s.ReadSeq), s.ManualUnread)
	} else {
		res, err = r.q.Exec(`UPDATE activity_receipts SET read_seq = ?, manual_unread = ?, rev = ?
			WHERE owner = ? AND branch = ? AND rev = ?`,
			int64(s.ReadSeq), s.ManualUnread, int64(expected)+1, string(s.Owner), string(s.Branch), int64(expected))
	}
	if err == nil {
		err = query.ExpectOne(res)
	}
	return conflict(err)
}

type trees struct {
	q query.Q
	e store.Engine
}

// Lock is a locking read of the version row on PG, reporting whether the
// tree has a row; SQLite's one writer already serializes every writer Tx.
func (t trees) Lock(_ context.Context, o kernel.OwnerID, tree kernel.TreeID) (bool, error) {
	var v int64
	err := t.q.QueryRow(`SELECT version FROM activity_trees WHERE owner = ? AND tree = ?`+query.Pick(t.e, " FOR UPDATE", ""),
		string(o), string(tree)).Scan(&v)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("activity: lock tree %s: %w", tree, err)
	}
	return true, nil
}

// Bump is one statement on both engines: the upsert takes the row lock
// (PG) or runs on the one writer (SQLite) and returns the new version.
func (t trees) Bump(_ context.Context, o kernel.OwnerID, tree kernel.TreeID) (kernel.Seq, error) {
	var v int64
	err := t.q.QueryRow(`INSERT INTO activity_trees (owner, tree, version) VALUES (?, ?, 1)
		ON CONFLICT (owner, tree) DO UPDATE SET version = activity_trees.version + 1
		RETURNING version`, string(o), string(tree)).Scan(&v)
	if err != nil {
		return 0, fmt.Errorf("activity: bump tree %s: %w", tree, err)
	}
	return kernel.Seq(v), nil
}

func (t trees) Drop(_ context.Context, o kernel.OwnerID, tree kernel.TreeID) error {
	_, err := t.q.Exec(`DELETE FROM activity_trees WHERE owner = ? AND tree = ?`, string(o), string(tree))
	return err
}
