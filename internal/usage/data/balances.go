package data

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
	"github.com/mochyai/mochy/internal/usage/app"
	"github.com/mochyai/mochy/internal/usage/domain"
)

type balances struct{ q query.Q }

// Admit reads and locks an existing balance row (FOR NO KEY UPDATE on PG,
// plain SELECT on SQLite's single writer) without issuing a no-op UPDATE. On
// first use it inserts grant with ON CONFLICT DO NOTHING RETURNING balance,
// re-reading under the lock if a concurrent first use won the insert.
func (b balances) Admit(_ context.Context, owner kernel.OwnerID, channel string, grant int64) (int64, error) {
	selectSQL := `SELECT balance FROM usage_balances WHERE owner = ? AND channel_id = ?` +
		query.Pick(b.q.Engine(), " FOR NO KEY UPDATE", "")
	var balance int64
	err := b.q.QueryRow(selectSQL, string(owner), channel).Scan(&balance)
	if err == nil {
		return balance, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return 0, fmt.Errorf("usage: balance %s/%s: %w", owner, channel, err)
	}
	err = b.q.QueryRow(`INSERT INTO usage_balances (owner, channel_id, balance) VALUES (?, ?, ?)
		ON CONFLICT (owner, channel_id) DO NOTHING RETURNING balance`,
		string(owner), channel, grant).Scan(&balance)
	if err == nil {
		return balance, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return 0, fmt.Errorf("usage: balance %s/%s: %w", owner, channel, err)
	}
	// A concurrent first-use Tx won the INSERT; PG's conflict arbiter waited
	// for it to commit, so a fresh SELECT observes and locks the committed row.
	if err := b.q.QueryRow(selectSQL, string(owner), channel).Scan(&balance); err != nil {
		return 0, fmt.Errorf("usage: balance %s/%s: %w", owner, channel, err)
	}
	return balance, nil
}

func (b balances) Lock(_ context.Context, owner kernel.OwnerID, channel string) (int64, error) {
	var amount int64
	err := b.q.QueryRow(`SELECT balance FROM usage_balances WHERE owner = ? AND channel_id = ?`+
		query.Pick(b.q.Engine(), " FOR UPDATE", ""), string(owner), channel).Scan(&amount)
	return amount, err
}

func (b balances) Charge(_ context.Context, owner kernel.OwnerID, channel string, micro int64) error {
	if micro == 0 {
		return nil
	}
	if _, err := b.q.Exec(`UPDATE usage_balances SET balance = balance - ? WHERE owner = ? AND channel_id = ?`,
		micro, string(owner), channel); err != nil {
		return fmt.Errorf("usage: charge %s/%s: %w", owner, channel, err)
	}
	return nil
}

func (b balances) Credit(_ context.Context, in domain.CreditSpec, at time.Time) (app.CreditResult, error) {
	var out app.CreditResult
	id, owner := string(in.ID), string(in.Owner)
	r, err := b.q.Exec(`INSERT INTO usage_credits(credit_id,owner,channel_id,amount,reason,created_at)
 VALUES(?,?,?,?,?,?) ON CONFLICT(credit_id) DO NOTHING`, id, owner, in.ChannelID, in.Amount, in.Reason, at)
	if err != nil {
		return out, err
	}
	n, err := r.RowsAffected()
	if err != nil {
		return out, err
	}
	if n == 0 {
		// Replays must not take the balance writer lock or grant a second time.
		err = b.q.QueryRow(`SELECT b.balance FROM usage_credits c JOIN usage_balances b
 ON b.owner=c.owner AND b.channel_id=c.channel_id
 WHERE c.credit_id=? AND c.owner=? AND c.channel_id=? AND c.amount=?`, id, owner, in.ChannelID, in.Amount).Scan(&out.Balance)
		if errors.Is(err, store.ErrNotFound) {
			return out, domain.ErrCreditConflict
		}
		return out, err
	}
	if in.Amount > domain.MaxBalanceMicro {
		return out, domain.ErrBalanceOverflow
	}
	limit := domain.MaxBalanceMicro - in.Amount
	if in.Grant > limit {
		// A changed grant can rule out creation without ruling out a credit
		// to an existing balance. Never form the overflowing initial sum.
		err = b.q.QueryRow(`UPDATE usage_balances SET balance=balance+?
 WHERE owner=? AND channel_id=? AND balance<=? RETURNING balance`,
			in.Amount, owner, in.ChannelID, limit).Scan(&out.Balance)
	} else {
		err = b.q.QueryRow(`INSERT INTO usage_balances(owner,channel_id,balance) VALUES(?,?,?)
 ON CONFLICT(owner,channel_id) DO UPDATE SET balance=usage_balances.balance+?
 WHERE usage_balances.balance<=? RETURNING balance`,
			owner, in.ChannelID, in.Grant+in.Amount, in.Amount, limit).Scan(&out.Balance)
	}
	if errors.Is(err, store.ErrNotFound) {
		return out, domain.ErrBalanceOverflow
	}
	out.Applied = err == nil
	return out, err
}
