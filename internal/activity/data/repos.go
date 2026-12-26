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

// LockForFold locks the tree version row on PostgreSQL and skips the read on
// SQLite when existence is not needed, since SQLite's single writer already
// serializes all writer transactions.
func (t trees) LockForFold(ctx context.Context, o kernel.OwnerID, tree kernel.TreeID, needExistence bool) (bool, error) {
	if t.e == store.EngineSQLite && !needExistence {
		return false, nil
	}
	return t.Lock(ctx, o, tree)
}

// CommitFold applies the fold's entry changes and bumps (or drops) the tree
// version row. On PostgreSQL, single-batch folds run in one atomic writable
// CTE; empty change sets run only Bump or Drop without empty CTE clauses.
func (t trees) CommitFold(ctx context.Context, o kernel.OwnerID, tree kernel.TreeID, cs []domain.Change, drop bool) error {
	var (
		removes []kernel.BranchID
		puts    []domain.Entry
	)
	for _, c := range cs {
		if c.Removed {
			removes = append(removes, c.Entry.Branch)
		} else {
			puts = append(puts, c.Entry)
		}
	}
	if len(puts) == 0 && len(removes) == 0 {
		if drop {
			return t.Drop(ctx, o, tree)
		}
		_, err := t.Bump(ctx, o, tree)
		return err
	}
	if t.e == store.EnginePG && len(cs) <= entryBatchSize {
		return t.commitFoldPG(o, tree, removes, puts, drop)
	}
	er := entries{t.q}
	if len(removes) > 0 {
		if err := er.RemoveMany(ctx, o, removes); err != nil {
			return err
		}
	}
	if len(puts) > 0 {
		if err := er.PutMany(ctx, puts); err != nil {
			return err
		}
	}
	if drop {
		return t.Drop(ctx, o, tree)
	}
	_, err := t.Bump(ctx, o, tree)
	return err
}

func (t trees) commitFoldPG(o kernel.OwnerID, tree kernel.TreeID, removes []kernel.BranchID, puts []domain.Entry, drop bool) error {
	// Fast path: 1-row upsert + tree bump (the 99% hot path).
	if len(removes) == 0 && len(puts) == 1 && !drop {
		e := puts[0]
		body, err := encodeEntry(e)
		if err != nil {
			return err
		}
		var v int64
		err = t.q.QueryRow(`WITH upsert_entries AS (
			INSERT INTO activity_entries (branch, owner, tree, listed, title, preview, body)
			VALUES (?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT (branch) DO UPDATE SET listed = excluded.listed,
				title = excluded.title, preview = excluded.preview, body = excluded.body
		)
		INSERT INTO activity_trees (owner, tree, version) VALUES (?, ?, 1)
		ON CONFLICT (owner, tree) DO UPDATE SET version = activity_trees.version + 1
		RETURNING version`,
			string(e.Branch), string(e.Owner), string(e.Tree), e.Listed, e.Title, e.Preview.Text, body,
			string(o), string(tree)).Scan(&v)
		if err != nil {
			return fmt.Errorf("activity: commit fold %s: %w", tree, err)
		}
		return nil
	}
	var (
		b    strings.Builder
		args []any
		ctes int
	)
	addCTE := func(clause string) {
		if ctes == 0 {
			b.WriteString("WITH ")
		} else {
			b.WriteString(", ")
		}
		b.WriteString(clause)
		ctes++
	}
	if len(removes) > 0 {
		m := marks(len(removes))
		bArgs := make([]any, len(removes))
		for i, br := range removes {
			bArgs[i] = string(br)
		}
		addCTE(`rem_entries AS (DELETE FROM activity_entries WHERE branch IN (` + m + `))`)
		args = append(args, bArgs...)
		addCTE(`rem_receipts AS (DELETE FROM activity_receipts WHERE owner = ? AND branch IN (` + m + `))`)
		args = append(args, string(o))
		args = append(args, bArgs...)
	}
	if len(puts) > 0 {
		var pb strings.Builder
		pb.WriteString(`upsert_entries AS (INSERT INTO activity_entries (branch, owner, tree, listed, title, preview, body) VALUES `)
		for i, e := range puts {
			body, err := encodeEntry(e)
			if err != nil {
				return err
			}
			if i > 0 {
				pb.WriteString(", ")
			}
			pb.WriteString(`(?, ?, ?, ?, ?, ?, ?)`)
			args = append(args, string(e.Branch), string(e.Owner), string(e.Tree), e.Listed, e.Title, e.Preview.Text, body)
		}
		pb.WriteString(` ON CONFLICT (branch) DO UPDATE SET listed = excluded.listed, title = excluded.title, preview = excluded.preview, body = excluded.body)`)
		addCTE(pb.String())
	}
	if drop {
		b.WriteString(` DELETE FROM activity_trees WHERE owner = ? AND tree = ?`)
		args = append(args, string(o), string(tree))
		if _, err := t.q.Exec(b.String(), args...); err != nil {
			return fmt.Errorf("activity: commit drop %s: %w", tree, err)
		}
		return nil
	}
	b.WriteString(` INSERT INTO activity_trees (owner, tree, version) VALUES (?, ?, 1) ON CONFLICT (owner, tree) DO UPDATE SET version = activity_trees.version + 1 RETURNING version`)
	args = append(args, string(o), string(tree))
	var v int64
	if err := t.q.QueryRow(b.String(), args...).Scan(&v); err != nil {
		return fmt.Errorf("activity: commit fold %s: %w", tree, err)
	}
	return nil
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
