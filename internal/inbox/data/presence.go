package data

import (
	"context"
	"time"

	"github.com/mochyai/mochy/internal/inbox/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// presence implements app.PresenceRepo in one Tx or read snapshot: one row per client.
type presence struct{ q store.Snapshot }

func (r presence) Get(_ context.Context, o kernel.OwnerID, root kernel.RunID) (domain.Presence, error) {
	return getPresence(query.Of(r.q), o, root)
}

func getPresence(q query.Q, o kernel.OwnerID, root kernel.RunID) (domain.Presence, error) {
	rows, err := q.Query(`SELECT client, seq, expires_at FROM inbox_presence WHERE owner = ? AND root_run = ?`,
		string(o), string(root))
	ls, err := collect(rows, err, func(sc scanner) (domain.Lease, error) {
		var l domain.Lease
		err := sc.Scan(&l.Client, &l.Seq, &l.Until)
		return l, err
	})
	if err != nil {
		return domain.Presence{}, err
	}
	return domain.RestorePresence(domain.PresenceKey{Owner: o, RootRun: root}, ls), nil
}

// Put writes one client's lease. A row whose seq is newer than l's was
// written by a later report of that client and stays (seq 0 is unordered),
// so of two concurrent reports the newer one wins without a CAS.
func (r presence) Put(_ context.Context, k domain.PresenceKey, l domain.Lease) error {
	_, err := query.Of(r.q).Exec(`INSERT INTO inbox_presence (owner, root_run, client, seq, expires_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (owner, root_run, client) DO UPDATE SET seq = excluded.seq, expires_at = excluded.expires_at
		WHERE excluded.seq = 0 OR inbox_presence.seq <= excluded.seq`,
		string(k.Owner), string(k.RootRun), l.Client, l.Seq, l.Until)
	return err
}

func (r presence) PurgeExpired(_ context.Context, before time.Time) (int, error) {
	return affected(query.Of(r.q).Exec(`DELETE FROM inbox_presence WHERE (owner, root_run, client) IN
		(SELECT owner, root_run, client FROM inbox_presence WHERE expires_at < ? LIMIT ?)`, before, purgeBatch))
}
