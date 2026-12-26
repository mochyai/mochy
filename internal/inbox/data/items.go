package data

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/inbox/app"
	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

const itemCols = "seq, id, owner, branch, kind, mode, content, idem_key, state, claimed_by, queued_at, version, request_hash, sent_request_hash, config"

// items implements app.ItemRepo in one Tx. Seq comes from the table's
// auto-increment key, so it may have gaps (D-inbox-2).
type items struct {
	e  store.Engine
	tx store.Tx
}

func (r items) InsertIfAbsent(_ context.Context, it domain.Item) (domain.Item, bool, error) {
	content, err := jsonText(it.Content())
	if err != nil {
		return domain.Item{}, false, err
	}
	var seq int64
	err = query.Of(r.tx).QueryRow(`INSERT INTO inbox_items (id, owner, branch, kind, mode, content, idem_key, state, claimed_by, queued_at, version, request_hash, sent_request_hash, config)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?) ON CONFLICT DO NOTHING RETURNING seq`,
		string(it.ID()), string(it.Owner()), string(it.Branch()), string(it.Kind()), string(it.Mode()), content,
		string(it.Key()), string(it.State()), string(it.ClaimedBy()), it.QueuedAt(), nonNil(it.RequestHash()), nonNil(it.SentHash()), nonNil(it.Config())).Scan(&seq)
	if errors.Is(err, store.ErrNotFound) {
		// The (owner, idem_key) row exists; its ID is derived from the same key.
		stored, _, err := r.one("owner = ? AND idem_key = ?", string(it.Owner()), string(it.Key()))
		return stored, false, err
	}
	if err != nil {
		return domain.Item{}, false, err
	}
	s := it.Snapshot()
	s.Seq = domain.Seq(seq)
	stored, err := domain.RestoreItem(s)
	return stored, true, err
}

func (r items) Get(_ context.Context, id domain.ItemID) (domain.Item, int64, error) {
	return r.one("id = ?", string(id))
}

func (r items) one(where string, args ...any) (domain.Item, int64, error) {
	v, err := scanItem(query.Of(r.tx).QueryRow(`SELECT `+itemCols+` FROM inbox_items WHERE `+where, args...))
	if err != nil {
		return domain.Item{}, 0, notFound(err, fmt.Sprintf("item %v", args))
	}
	return v.Item, v.Version, nil
}

// Save rewrites mode, state and claimant; leaving Pending stamps ended_at.
func (r items) Save(_ context.Context, it domain.Item, version int64) error {
	ended := "ended_at"
	if it.State() != domain.StatePending {
		ended = "coalesce(ended_at, " + nowSQL(r.e) + ")"
	}
	res, err := query.Of(r.tx).Exec(`UPDATE inbox_items SET mode = ?, state = ?, claimed_by = ?, ended_at = `+ended+`,
		version = version + 1 WHERE id = ? AND version = ?`,
		string(it.Mode()), string(it.State()), string(it.ClaimedBy()), string(it.ID()), version)
	if err != nil {
		return err
	}
	return query.ExpectOne(res)
}

func (r items) Pending(_ context.Context, b kernel.BranchID) ([]app.VersionedItem, error) {
	return pendingItems(query.Of(r.tx), b)
}

func (r items) HasPending(_ context.Context, b kernel.BranchID) (bool, error) {
	var one int
	err := query.Of(r.tx).QueryRow(`SELECT 1 FROM inbox_items WHERE branch = ? AND state = ? LIMIT 1`,
		string(b), string(domain.StatePending)).Scan(&one)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	return err == nil, err
}

func pendingItems(q query.Q, b kernel.BranchID) ([]app.VersionedItem, error) {
	rows, err := q.Query(`SELECT `+itemCols+` FROM inbox_items WHERE branch = ? AND state = ? ORDER BY seq`,
		string(b), string(domain.StatePending))
	return collect(rows, err, scanItem)
}

func (r items) PendingTurns(_ context.Context, b kernel.BranchID) ([]app.VersionedItem, error) {
	rows, err := query.Of(r.tx).Query(`SELECT `+itemCols+` FROM inbox_items WHERE branch = ? AND state = ? AND kind = ? ORDER BY seq`,
		string(b), string(domain.StatePending), string(domain.Turn))
	return collect(rows, err, scanItem)
}

func (r items) ForgetBranches(_ context.Context, bs []kernel.BranchID) error {
	if len(bs) == 0 {
		return nil
	}
	in, args := inBranches("branch", bs)
	_, err := query.Of(r.tx).Exec(`DELETE FROM inbox_items WHERE `+in, args...)
	return err
}

func (r items) PurgeTerminal(_ context.Context, before time.Time) (int, error) {
	return affected(query.Of(r.tx).Exec(`DELETE FROM inbox_items WHERE seq IN
		(SELECT seq FROM inbox_items WHERE ended_at < ? LIMIT ?)`, before, purgeBatch))
}

func scanItem(sc scanner) (app.VersionedItem, error) {
	var (
		seq, version                                                int64
		id, owner, branch, kind, mode, content, key, state, claimed string
		queuedAt                                                    time.Time
		hash, sentHash, config                                      []byte
	)
	if err := sc.Scan(&seq, &id, &owner, &branch, &kind, &mode, &content, &key, &state, &claimed, &queuedAt, &version, &hash, &sentHash, &config); err != nil {
		return app.VersionedItem{}, err
	}
	var c domain.Content
	if err := json.Unmarshal([]byte(content), &c); err != nil {
		return app.VersionedItem{}, fmt.Errorf("inbox: item %s content: %w", id, err)
	}
	it, err := domain.RestoreItem(domain.ItemSnapshot{ID: domain.ItemID(id), Owner: kernel.OwnerID(owner),
		Branch: kernel.BranchID(branch), Kind: domain.ItemKind(kind), Mode: domain.Mode(mode), Content: c,
		Key: domain.IdempotencyKey(key), Seq: domain.Seq(seq), State: domain.ItemState(state),
		ClaimedBy: kernel.RunID(claimed), QueuedAt: queuedAt, RequestHash: hash, SentHash: sentHash, Config: config})
	return app.VersionedItem{Item: it, Version: version}, err
}
