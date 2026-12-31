package sql

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// reader implements app.Reader over run: a read snapshot outside a Tx, or
// the Tx itself.
type reader struct {
	db  store.DB
	run func(ctx context.Context, fn func(store.Snapshot) error) error
}

// Snapshot opens one snapshot through run (inside a Tx, the Tx itself) and
// gives fn a reader bound to it.
func (r reader) Snapshot(ctx context.Context, fn func(app.Reader) error) error {
	return r.run(ctx, func(rh store.Snapshot) error {
		return fn(reader{db: r.db, run: func(_ context.Context, f func(store.Snapshot) error) error { return f(rh) }})
	})
}

func (r reader) At(sn store.Snapshot) app.Reader {
	if sn == nil {
		return r
	}
	return reader{db: r.db, run: func(_ context.Context, f func(store.Snapshot) error) error { return f(sn) }}
}

func (r reader) GetPairing(ctx context.Context, id domain.PairingID) (*domain.Pairing, int64, error) {
	return r.pairing(ctx, `id = ?`, string(id))
}

func (r reader) PairingByCode(ctx context.Context, c domain.PairingCode) (*domain.Pairing, int64, error) {
	return r.pairing(ctx, `code = ?`, string(c))
}

func (r reader) PairingByToken(ctx context.Context, d domain.TokenDigest) (*domain.Pairing, int64, error) {
	return r.pairing(ctx, `token_digest = ?`, []byte(d))
}

func (r reader) pairing(ctx context.Context, where string, arg any) (p *domain.Pairing, ver int64, err error) {
	err = r.run(ctx, func(rh store.Snapshot) error {
		p, ver, err = scanPairing(query.Of(rh).QueryRow(`SELECT `+pairingCols+` FROM machine_pairings WHERE `+where, arg))
		return err
	})
	return p, ver, err
}

func (r reader) GetMachine(ctx context.Context, id kernel.MachineID) (m *domain.Machine, ver int64, err error) {
	err = r.run(ctx, func(rh store.Snapshot) error {
		q := query.Of(rh)
		m, ver, err = scanMachine(q.QueryRow(`SELECT `+machineReadCols+` FROM machine_machines WHERE id = ?`, string(id)))
		return err
	})
	return m, ver, err
}

func (r reader) ListMachines(ctx context.Context, o kernel.OwnerID) (out []*domain.Machine, err error) {
	err = r.run(ctx, func(rh store.Snapshot) error {
		q := query.Of(rh)
		out, err = queryAll(q, scanMachine, `SELECT `+machineReadCols+` FROM machine_machines WHERE owner = ? ORDER BY id`, string(o))
		return err
	})
	return out, err
}

func (r reader) Holding(ctx context.Context, id kernel.MachineID) (h domain.Holding, err error) {
	err = r.run(ctx, func(rh store.Snapshot) error {
		infos, err := r.db.Leases().Get(rh, domain.LeaseKey(id))
		if err != nil || len(infos) == 0 {
			return err // none: never taken
		}
		h = holdingOf(infos[0])
		return nil
	})
	return h, err
}

func holdingOf(info store.LeaseInfo) domain.Holding {
	return domain.Holding{Epoch: domain.Epoch(info.Ref.Gen), Held: info.Holder != "", Live: info.Live}
}

func (r reader) GetCall(ctx context.Context, id domain.CallID) (c *domain.Call, ver int64, err error) {
	err = r.run(ctx, func(rh store.Snapshot) error {
		q := query.Of(rh)
		c, ver, err = scanCall(q.QueryRow(`SELECT `+callCols+` FROM machine_calls WHERE id = ?`, string(id)))
		return err
	})
	return c, ver, err
}

func (r reader) ListCalls(ctx context.Context, f app.CallFilter) (out []*domain.Call, err error) {
	sql := `SELECT ` + callCols + ` FROM machine_calls WHERE machine_id = ? AND state <> ?`
	args := []any{string(f.Machine), int64(domain.CallEndedState)}
	if len(f.States) > 0 {
		sql = `SELECT ` + callCols + ` FROM machine_calls WHERE machine_id = ? AND state IN (?` +
			strings.Repeat(", ?", len(f.States)-1) + `)`
		args = args[:1]
		for _, s := range f.States {
			args = append(args, int64(s))
		}
	}
	err = r.run(ctx, func(rh store.Snapshot) error {
		q := query.Of(rh)
		out, err = queryAll(q, scanCall, sql+` ORDER BY id`, args...)
		return err
	})
	return out, err
}

func (r reader) ReadBody(ctx context.Context, id domain.CallID, after kernel.Seq, limit int) (out []domain.BodyChunk, err error) {
	err = r.run(ctx, func(rh store.Snapshot) error {
		out = nil
		for rec, err := range r.db.Logs().Range(rh, bodyTable, string(id), after, after+kernel.Seq(limit)) {
			if errors.Is(err, store.ErrNotFound) {
				return nil // no body yet
			}
			if err != nil {
				return err
			}
			ch, err := chunkOf(rec)
			if err != nil {
				return err
			}
			out = append(out, ch)
		}
		return nil
	})
	return out, err
}

func (r reader) DeadCallers(ctx context.Context, refs []kernel.LeaseRef) (map[kernel.LeaseRef]bool, error) {
	return relayapp.DeadCallers(ctx, r.db, refs)
}

// ListDue returns open calls past their deadline, machines with a holding
// that is not connected and whose end is not recorded, and machines with
// open calls that are not deferred orders waiting in the queue.
func (r reader) ListDue(ctx context.Context, now time.Time) (d app.DueSet, err error) {
	err = r.run(ctx, func(rh store.Snapshot) error {
		q := query.Of(rh)
		d = app.DueSet{}
		// IN, not <> Ended, so the open-deadline index is used instead of a
		// scan through every ended call's payload.
		calls, err := queryAll(q, scanID, `SELECT id FROM machine_calls WHERE state IN (?, ?, ?) AND deadline <= ? ORDER BY id`,
			int64(domain.CallQueuedState), int64(domain.CallDispatchedState), int64(domain.CallCancelRequestedState), now)
		if err != nil {
			return err
		}
		for _, id := range calls {
			d.Calls = append(d.Calls, domain.CallID(id))
		}
		busy, err := queryAll(q, scanID, `SELECT DISTINCT machine_id FROM machine_calls
			WHERE state IN (?, ?) OR (state = ? AND NOT durable) ORDER BY machine_id`,
			int64(domain.CallDispatchedState), int64(domain.CallCancelRequestedState), int64(domain.CallQueuedState))
		if err != nil {
			return err
		}
		unended, err := r.unended(q, rh)
		if err != nil {
			return err
		}
		for _, id := range slices.Compact(slices.Sorted(slices.Values(append(busy, unended...)))) {
			d.Machines = append(d.Machines, kernel.MachineID(id))
		}
		return nil
	})
	return d, err
}

// unended lists the machines not revoked whose key is not connected at a
// gen past their recorded end.
func (r reader) unended(q query.Q, rh store.Snapshot) ([]string, error) {
	ms, err := queryAll(q, scanEnded, `SELECT id, ended_epoch FROM machine_machines WHERE revoked_at IS NULL`)
	if err != nil || len(ms) == 0 {
		return nil, err
	}
	ended := make(map[string]int64, len(ms))
	keys := make([]string, len(ms))
	for i, m := range ms {
		keys[i] = domain.LeaseKey(kernel.MachineID(m.id))
		ended[keys[i]] = m.epoch
	}
	infos, err := r.db.Leases().Get(rh, keys...)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, info := range infos {
		if h := holdingOf(info); !h.Connected() && int64(h.Epoch) > ended[info.Ref.Key] {
			out = append(out, strings.TrimPrefix(info.Ref.Key, domain.LeaseKey("")))
		}
	}
	return out, nil
}

type endedRow struct {
	id    string
	epoch int64
}

func scanEnded(r scanner) (endedRow, int64, error) {
	var e endedRow
	return e, 0, r.Scan(&e.id, &e.epoch)
}

func scanID(r scanner) (string, int64, error) {
	var id string
	return id, 0, r.Scan(&id)
}

func queryAll[T any](q query.Q, scan func(scanner) (T, int64, error), sql string, args ...any) ([]T, error) {
	rows, err := q.Query(sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []T
	for rows.Next() {
		v, _, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
