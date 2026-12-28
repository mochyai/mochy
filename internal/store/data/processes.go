package data

import (
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// Processes implements app.ProcessRepo on store_processes (holder,
// expires_at), one row per process identity, timed by the DB clock. A row
// past its expiry, marked dead or deleted counts as dead.
type Processes struct{ e store.Engine }

// Register inserts the liveness row of a new identity, idempotently updating
// expires_at if a prior Register commit succeeded after an ambiguous error
// (no lease can exist for holder until Register completes and marks it live).
func (p Processes) Register(tx query.Q, holder string, ttl time.Duration) error {
	_, err := tx.Exec(`INSERT INTO store_processes (holder, expires_at) VALUES (?, `+plusSQL(p.e)+`)
		ON CONFLICT (holder) DO UPDATE SET expires_at = EXCLUDED.expires_at`,
		holder, micros(ttl))
	return err
}

// Renew extends holder's row only while it is unexpired: an expired row is
// never rescued. ok=false means the identity is dead.
func (p Processes) Renew(tx query.Q, holder string, ttl time.Duration) (bool, error) {
	r, err := tx.Exec(`UPDATE store_processes SET expires_at = `+plusSQL(p.e)+`
		WHERE holder = ? AND expires_at > `+nowSQL(p.e), micros(ttl), holder)
	return affected(r, err)
}

// Owned lists the keys holder holds.
func (p Processes) Owned(q query.Q, holder string) ([]kernel.LeaseRef, error) {
	rs, err := q.Query(`SELECT key, gen FROM store_leases WHERE holder = ?`, holder)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []kernel.LeaseRef
	for rs.Next() {
		var r kernel.LeaseRef
		if err := rs.Scan(&r.Key, &r.Gen); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rs.Err()
}

// Let releases ref only while holder still holds that gen.
func (p Processes) Let(tx query.Q, ref kernel.LeaseRef, holder string) (bool, error) {
	r, err := tx.Exec(`UPDATE store_leases SET holder = '' WHERE key = ? AND gen = ? AND holder = ?`,
		ref.Key, ref.Gen, holder)
	return affected(r, err)
}

// Live lists the unexpired holders and the earliest expiry among them.
func (p Processes) Live(q query.Q) ([]string, time.Time, error) {
	rs, err := q.Query(`SELECT holder, expires_at FROM store_processes WHERE expires_at > ` + nowSQL(p.e) +
		` ORDER BY expires_at`)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer rs.Close()
	var holders []string
	var next time.Time
	for rs.Next() {
		var h string
		var at time.Time
		if err := rs.Scan(&h, &at); err != nil {
			return nil, time.Time{}, err
		}
		if len(holders) == 0 {
			next = at
		}
		holders = append(holders, h)
	}
	return holders, next, rs.Err()
}

// Peers lists the unexpired holders other than me and how long, by the DB
// clock, until the first of them expires (zero when there is none).
func (p Processes) Peers(q query.Q, me string) ([]string, time.Duration, error) {
	rs, err := q.Query(`SELECT holder, expires_at, `+nowSQL(p.e)+` FROM store_processes
		WHERE holder <> ? AND expires_at > `+nowSQL(p.e)+` ORDER BY expires_at`, me)
	if err != nil {
		return nil, 0, err
	}
	defer rs.Close()
	var holders []string
	var wait time.Duration
	for rs.Next() {
		var h string
		var at, now time.Time
		if err := rs.Scan(&h, &at, &now); err != nil {
			return nil, 0, err
		}
		if len(holders) == 0 {
			wait = max(at.Sub(now), time.Microsecond)
		}
		holders = append(holders, h)
	}
	return holders, wait, rs.Err()
}

// ExpireAllBut marks dead every row whose holder does not start with boot.
func (p Processes) ExpireAllBut(tx query.Q, boot string) (int64, error) {
	r, err := tx.Exec(`UPDATE store_processes SET expires_at = `+nowSQL(p.e)+`
		WHERE substr(holder, 1, ?) <> ? AND expires_at > `+nowSQL(p.e), int64(len(boot)), boot)
	if err != nil {
		return 0, err
	}
	return r.RowsAffected()
}

// Retire marks holder's row dead: it expires at the DB clock now.
func (p Processes) Retire(tx query.Q, holder string) error {
	_, err := tx.Exec(`UPDATE store_processes SET expires_at = `+nowSQL(p.e)+` WHERE holder = ?`, holder)
	return err
}

// Delete removes holder's row.
func (p Processes) Delete(tx query.Q, holder string) error {
	_, err := tx.Exec(`DELETE FROM store_processes WHERE holder = ?`, holder)
	return err
}

// Purge deletes rows dead for longer than age; a deleted row counts as
// dead as an expired one does.
func (p Processes) Purge(tx query.Q, age time.Duration) error {
	_, err := tx.Exec(`DELETE FROM store_processes WHERE expires_at < `+plusSQL(p.e), -micros(age))
	return err
}
