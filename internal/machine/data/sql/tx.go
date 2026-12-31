package sql

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/machine/app"
	"github.com/mochyai/mochy/internal/machine/domain"
	relayapp "github.com/mochyai/mochy/internal/relay/app"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// AccountHintTopic is the pref hint topic published whenever an owner's
// machine list or connection status changes.
const AccountHintTopic = "machines"

// tx implements app.Tx on one store transaction.
type tx struct {
	reader
	s  *Store
	tx store.Tx
	// err is the first failed hint publish; it fails the commit.
	err error
}

func placeholders(n int) string { return "?" + strings.Repeat(", ?", n-1) }

// insert adds one row; an existing primary or unique key is ErrConflict.
func (t *tx) insert(table, cols string, args []any) error {
	n := strings.Count(cols, ",") + 1
	res, err := query.Of(t.tx).Exec(`INSERT INTO `+table+` (`+cols+`) VALUES (`+placeholders(n)+`) ON CONFLICT DO NOTHING`, args...)
	if err != nil {
		return err
	}
	return mapErr(query.ExpectOne(res))
}

// update rewrites the row of id at version, moving the version on.
func (t *tx) update(table, cols, idCol string, args []any, version int64) error {
	names := strings.Split(cols, ",")
	set := make([]string, 0, len(names))
	for _, c := range names[1:] { // the id column is not rewritten
		if c = strings.TrimSpace(c); c != "version" {
			set = append(set, c+" = ?")
		}
	}
	sql := `UPDATE ` + table + ` SET ` + strings.Join(set, ", ") + `, version = version + 1 WHERE ` + idCol + ` = ? AND version = ?`
	vals := make([]any, 0, len(args)+1)
	vals = append(append(append(vals, args[1:]...), args[0]), version)
	res, err := query.Of(t.tx).Exec(sql, vals...)
	if err != nil {
		return err
	}
	return mapErr(query.ExpectOne(res))
}

func (t *tx) CreateMachine(m *domain.Machine) error {
	margs, err := machineArgs(m)
	if err != nil {
		return err
	}
	if err := t.insert("machine_machines", machineCols, append(margs, int64(1))); err != nil {
		return err
	}
	if err := t.insertLegacyHolder(m.ID()); err != nil {
		return err
	}
	return t.emitAccountHint(m.Owner())
}

// insertLegacyHolder writes the offline machine_holders row the previous
// release reads for every machine it lists or connects, so a rollback can
// serve machines created here; nothing here reads it. It goes with the
// table, one release later.
func (t *tx) insertLegacyHolder(id kernel.MachineID) error {
	return t.insert("machine_holders", `machine_id, state, epoch, process, grace_until, version`,
		[]any{string(id), int64(domain.StateOffline), int64(0), "", nil, int64(1)})
}

func (t *tx) SaveMachine(m *domain.Machine, version int64) error {
	args, err := machineArgs(m)
	if err != nil {
		return err
	}
	if err := t.update("machine_machines", machineCols, "id", args, version); err != nil {
		return err
	}
	return t.emitAccountHint(m.Owner())
}

// EndHolding moves the recorded end forward only, and leaves the version
// alone: it is not a write of the machine aggregate.
func (t *tx) EndHolding(id kernel.MachineID, end domain.HoldingEnd) error {
	var owner string
	err := query.Of(t.tx).QueryRow(`UPDATE machine_machines SET ended_epoch = ?, ended_at = ? WHERE id = ? AND ended_epoch < ? RETURNING owner`,
		int64(end.Epoch), nullTime(end.At), string(id), int64(end.Epoch)).Scan(&owner)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return t.emitAccountHint(kernel.OwnerID(owner))
}

func (t *tx) CreatePairing(p *domain.Pairing, now time.Time, max int) error {
	q := query.Of(t.tx)
	if err := t.lock("pairings"); err != nil {
		return err
	}
	if _, err := q.Exec(`DELETE FROM machine_pairings WHERE expires_at <= ?`, now); err != nil {
		return err
	}
	var open int
	if err := q.QueryRow(`SELECT count(*) FROM machine_pairings`).Scan(&open); err != nil {
		return err
	}
	if open >= max {
		return app.ErrPairingsFull
	}
	args, err := pairingArgs(p)
	if err != nil {
		return err
	}
	return t.insert("machine_pairings", pairingCols, append(args, int64(1)))
}

func (t *tx) SavePairing(p *domain.Pairing, version int64) error {
	args, err := pairingArgs(p)
	if err != nil {
		return err
	}
	return t.update("machine_pairings", pairingCols, "id", args, version)
}

func (t *tx) DeletePairing(id domain.PairingID, version int64) error {
	res, err := query.Of(t.tx).Exec(`DELETE FROM machine_pairings WHERE id = ? AND version = ?`, string(id), version)
	if err != nil {
		return err
	}
	return mapErr(query.ExpectOne(res))
}

func (t *tx) LockOwner(o kernel.OwnerID) (int, error) {
	if err := t.lock("owner/" + string(o)); err != nil {
		return 0, err
	}
	var n int
	err := query.Of(t.tx).QueryRow(`SELECT count(*) FROM machine_machines WHERE owner = ? AND origin = ? AND revoked_at IS NULL`,
		string(o), int64(domain.OriginPaired)).Scan(&n)
	return n, err
}

// lock seeds and row-locks name in machine_locks until the commit. SQLite
// has one writer, so the seeding write alone serializes there.
func (t *tx) lock(name string) error {
	q := query.Of(t.tx)
	if _, err := q.Exec(`INSERT INTO machine_locks (name) VALUES (?) ON CONFLICT DO NOTHING`, name); err != nil {
		return err
	}
	var got string
	return q.QueryRow(`SELECT name FROM machine_locks WHERE name = ?`+query.Pick(t.s.db.Engine(), " FOR UPDATE", ""), name).Scan(&got)
}

// CreateCall stores the row and opens its body stream, fenced by the
// holder lease of the call's own machine (D-machine-16).
func (t *tx) CreateCall(c *domain.Call) error {
	args, err := callArgs(c)
	if err != nil {
		return err
	}
	if err := t.insert("machine_calls", callCols, append(args, int64(1))); err != nil {
		return err
	}
	_, err = t.s.db.Logs().Create(t.tx, bodyTable, string(c.ID()), c.LeaseKey(), nil)
	return mapErr(err)
}

func (t *tx) SaveCall(c *domain.Call, version int64) error {
	args, err := callArgs(c)
	if err != nil {
		return err
	}
	return t.update("machine_calls", callCols, "id", args, version)
}

// PurgeCalls reads the ids first and deletes by them, so the three
// tables lose the same calls. The open-deadline index finds them: a call
// ends at the latest when its deadline is settled.
func (t *tx) PurgeCalls(before time.Time, limit int) (int, error) {
	q := query.Of(t.tx)
	ids, err := queryAll(q, scanID, `SELECT id FROM machine_calls WHERE state = ? AND deadline <= ? AND ended_at <= ?
		ORDER BY deadline, id LIMIT ?`, int64(domain.CallEndedState), before, before, int64(limit))
	if err != nil || len(ids) == 0 {
		return 0, err
	}
	keys := make([]any, len(ids))
	for i, id := range ids {
		keys[i] = id
	}
	in := "(?" + strings.Repeat(", ?", len(keys)-1) + ")"
	for _, del := range []string{`DELETE FROM ` + bodyTable + ` WHERE key IN `, `DELETE FROM ` + bodyTable + `_heads WHERE key IN `,
		`DELETE FROM machine_calls WHERE id IN `} {
		if _, err := q.Exec(del+in, keys...); err != nil {
			return 0, err
		}
	}
	return len(ids), nil
}

func (t *tx) AppendChunks(id domain.CallID, expectedSeq kernel.Seq, lease kernel.LeaseRef, chunks []domain.BodyChunk) error {
	evs, err := chunkEvents(chunks)
	if err != nil {
		return err
	}
	logs := t.s.db.Logs()
	if err := t.s.db.Leases().Check(t.tx, lease); err != nil {
		return mapErr(lostVerdict(t.tx, logs, bodyTable, string(id), lease, err))
	}
	return mapErr(logs.Append(t.tx, bodyTable, []store.AppendItem{{Key: string(id), ExpectedSeq: expectedSeq, Events: evs}})[0].Err)
}

func (t *tx) AcquireLease(key string) (kernel.LeaseRef, error) {
	ref, err := t.s.db.Leases().Acquire(t.tx, key, store.Steal())
	return ref, mapErr(err)
}

func (t *tx) CheckLease(ref kernel.LeaseRef) error {
	return mapErr(t.s.db.Leases().Check(t.tx, ref))
}

func (t *tx) CheckCaller(ref kernel.LeaseRef) (bool, error) {
	return relayapp.CheckCallerTx(t.tx, t.s.db, ref)
}

func (t *tx) ReleaseLease(ref kernel.LeaseRef) error {
	return mapErr(t.s.db.Leases().Release(t.tx, ref))
}

// FenceLease releases the current holding, so every ref of it fails its
// next check; the next Acquire moves Gen on.
func (t *tx) FenceLease(key string) error {
	infos, err := t.s.db.Leases().Get(t.tx, key)
	if err != nil || len(infos) == 0 {
		return err // none: never held, nothing to fence
	}
	if err := t.s.db.Leases().Release(t.tx, infos[0].Ref); err != nil && !errors.Is(err, store.ErrLeaseLost) {
		return err // ErrLeaseLost: already released
	}
	return nil
}

func (t *tx) Err() error { return t.err }

func (t *tx) Emit(topic string) {
	if err := t.s.db.Hints().Publish(t.tx, topic, nil); err != nil && t.err == nil {
		t.err = fmt.Errorf("machine: emit %s: %w", topic, err)
	}
}

func (t *tx) emitAccountHint(owner kernel.OwnerID) error {
	b, err := kernel.PrefHint{Owner: owner, Topic: AccountHintTopic}.Encode()
	if err != nil {
		err = fmt.Errorf("machine: encode %s hint: %w", AccountHintTopic, err)
		if t.err == nil {
			t.err = err
		}
		return err
	}
	if err := t.s.db.Hints().Publish(t.tx, kernel.PrefTopic, b); err != nil {
		err = fmt.Errorf("machine: emit %s hint: %w", AccountHintTopic, err)
		if t.err == nil {
			t.err = err
		}
		return err
	}
	return nil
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
