package data

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/mochyai/mochy/internal/environment/app"
	"github.com/mochyai/mochy/internal/environment/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// run gives fn the query surface of one transaction or snapshot.
type run func(ctx context.Context, fn func(query.Q) error) error

// runTx gives fn an active write transaction.
type runTx func(ctx context.Context, fn func(store.Tx) error) error

// branches implements app.BranchEnvRepo on environment_branches; applied
// approval refs are registered, unique, in environment_applied_approvals.
type branches struct {
	read    run
	writeTx runTx
	engine  store.Engine
	hints   store.Hints
}

var _ app.BranchEnvRepo = branches{}

func (r branches) Get(ctx context.Context, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	var (
		e   *domain.BranchEnv
		ver int64
	)
	err := r.read(ctx, func(q query.Q) error {
		var err error
		e, ver, err = getBranch(q, b, "")
		return err
	})
	return e, ver, err
}

func (r branches) GetIn(h store.Snapshot, b kernel.BranchID) (*domain.BranchEnv, int64, error) {
	return getBranch(query.Of(h), b, "")
}

func (r branches) LockShared(ctx context.Context, b kernel.BranchID) (*domain.BranchEnv, error) {
	var e *domain.BranchEnv
	suffix := query.Pick(r.engine, " FOR SHARE", "")
	err := r.writeTx(ctx, func(tx store.Tx) error {
		got, _, err := getBranch(query.Of(tx), b, suffix)
		if err != nil {
			return err
		}
		e = got
		return nil
	})
	return e, err
}

func getBranch(q query.Q, b kernel.BranchID, lockSuffix string) (*domain.BranchEnv, int64, error) {
	var (
		owner, tree, focus, mounts    string
		sbKey, sbHandle               string
		trust, boundaryID             string
		focusWorldID                  string
		envLocked                     bool
		mountedWorlds, unmountedMachs string
		ver                           int64
	)
	err := q.QueryRow(`SELECT owner, tree_id, focus_machine, focus_sandbox_key, focus_sandbox_handle, mounts, version, trust, boundary_id, focus_world_id, env_locked, mounted_worlds, unmounted_machines FROM environment_branches WHERE branch_id = ?`+lockSuffix,
		string(b)).Scan(&owner, &tree, &focus, &sbKey, &sbHandle, &mounts, &ver, &trust, &boundaryID, &focusWorldID, &envLocked, &mountedWorlds, &unmountedMachs)
	if err != nil {
		return nil, 0, fmt.Errorf("environment: branch %s: %w", b, err)
	}
	ms, err := decodeMounts(mounts)
	if err != nil {
		return nil, 0, fmt.Errorf("environment: branch %s: %w", b, err)
	}
	mw, err := decodeStringSlice(mountedWorlds, "mounted_worlds")
	if err != nil {
		return nil, 0, fmt.Errorf("environment: branch %s: %w", b, err)
	}
	um, err := decodeMachineIDs(unmountedMachs)
	if err != nil {
		return nil, 0, fmt.Errorf("environment: branch %s: %w", b, err)
	}
	return domain.RestoreBranchEnv(domain.BranchEnvSnapshot{
		Branch:            b,
		Owner:             kernel.OwnerID(owner),
		Tree:              kernel.TreeID(tree),
		Boundary:          domain.Boundary{Trust: domain.Trust(trust), ID: boundaryID},
		EnvLocked:         envLocked,
		Focus:             domain.Focus{Machine: kernel.MachineID(focus), Sandbox: domain.SandboxFocus{Key: sbKey, Handle: sbHandle}},
		FocusWorldID:      focusWorldID,
		Mounts:            ms,
		MountedWorlds:     mw,
		UnmountedMachines: um,
	}), ver, nil
}

// Save inserts the row at expectedVersion 0 and otherwise rewrites focus,
// mounts, lock state, and boundary at that version; owner and tree are never
// rewritten. Mutations (expectedVersion > 0) publish BranchHintTopic inside
// the same transaction so peer instances invalidate cached openings immediately.
func (r branches) Save(ctx context.Context, e *domain.BranchEnv, expectedVersion int64) (int64, error) {
	err := r.writeTx(ctx, func(tx store.Tx) error {
		if err := saveBranch(query.Of(tx), e, expectedVersion); err != nil {
			return err
		}
		if expectedVersion > 0 && r.hints != nil {
			return r.hints.Publish(tx, app.BranchHintTopic, []byte(e.Branch()))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return expectedVersion + 1, nil
}

func (r branches) ApplyApproval(ctx context.Context, e *domain.BranchEnv, expectedVersion int64, ref domain.ApprovalRef) (int64, error) {
	err := r.writeTx(ctx, func(tx store.Tx) error {
		q := query.Of(tx)
		res, err := q.Exec(`INSERT INTO environment_applied_approvals (run_id, tool_call_id, branch_id) VALUES (?, ?, ?) ON CONFLICT DO NOTHING`,
			string(ref.Run), ref.ToolCallID, string(e.Branch()))
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 0 {
			return app.ErrAlreadyApplied
		}
		// A conflict here fails the transaction, so the ref registered
		// above is rolled back with it.
		if err := saveBranch(q, e, expectedVersion); err != nil {
			return err
		}
		if r.hints != nil {
			return r.hints.Publish(tx, app.BranchHintTopic, []byte(e.Branch()))
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return expectedVersion + 1, nil
}

// DeleteBranches removes environment_branches and environment_applied_approvals
// rows for bs. Redelivery is idempotent.
func (r branches) DeleteBranches(ctx context.Context, bs []kernel.BranchID) error {
	if len(bs) == 0 {
		return nil
	}
	return r.writeTx(ctx, func(tx store.Tx) error {
		q := query.Of(tx)
		const chunkSize = 200
		for start := 0; start < len(bs); start += chunkSize {
			chunk := bs[start:min(start+chunkSize, len(bs))]
			ph := placeholders(len(chunk))
			args := make([]any, len(chunk))
			for i, b := range chunk {
				args[i] = string(b)
			}
			if _, err := q.Exec(`DELETE FROM environment_applied_approvals WHERE branch_id IN (`+ph+`)`, args...); err != nil {
				return fmt.Errorf("environment: purge applied approvals: %w", err)
			}
			if _, err := q.Exec(`DELETE FROM environment_branches WHERE branch_id IN (`+ph+`)`, args...); err != nil {
				return fmt.Errorf("environment: purge branches: %w", err)
			}
		}
		return nil
	})
}

func saveBranch(q query.Q, e *domain.BranchEnv, expectedVersion int64) error {
	s := e.Snapshot()
	mounts, err := encodeMounts(s.Mounts)
	if err != nil {
		return err
	}
	mountedWorlds, err := encodeStringSlice(s.MountedWorlds)
	if err != nil {
		return err
	}
	unmountedMachs, err := encodeMachineIDs(s.UnmountedMachines)
	if err != nil {
		return err
	}
	var res query.Result
	if expectedVersion == 0 {
		res, err = q.Exec(`INSERT INTO environment_branches (branch_id, owner, tree_id, focus_machine, focus_sandbox_key, focus_sandbox_handle, mounts, version, trust, boundary_id, focus_world_id, env_locked, mounted_worlds, unmounted_machines) VALUES (?, ?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			string(s.Branch), string(s.Owner), string(s.Tree), string(s.Focus.Machine), s.Focus.Sandbox.Key, s.Focus.Sandbox.Handle, mounts, string(s.Boundary.Trust), s.Boundary.ID, s.FocusWorldID, s.EnvLocked, mountedWorlds, unmountedMachs)
	} else {
		// owner and tree_id are immutable after creation; trust, boundary_id,
		// and env_locked update atomically under version CAS.
		res, err = q.Exec(`UPDATE environment_branches SET focus_machine = ?, focus_sandbox_key = ?, focus_sandbox_handle = ?, focus_world_id = ?, mounts = ?, trust = ?, boundary_id = ?, env_locked = ?, mounted_worlds = ?, unmounted_machines = ?, version = ? WHERE branch_id = ? AND version = ?`,
			string(s.Focus.Machine), s.Focus.Sandbox.Key, s.Focus.Sandbox.Handle, s.FocusWorldID, mounts, string(s.Boundary.Trust), s.Boundary.ID, s.EnvLocked, mountedWorlds, unmountedMachs, expectedVersion+1, string(s.Branch), expectedVersion)
	}
	if err != nil {
		return err
	}
	return query.ExpectOne(res)
}

// BackfillBranchFocusWorldID pins legacy branches focusing sandboxKey to worldID
// when focus_world_id is still empty.
func BackfillBranchFocusWorldID(tx store.Tx, sandboxKey, worldID string) (int64, error) {
	res, err := query.Of(tx).Exec(
		`UPDATE environment_branches SET focus_world_id = ? WHERE focus_sandbox_key = ? AND focus_world_id = ''`,
		worldID, sandboxKey,
	)
	if err != nil {
		return 0, fmt.Errorf("environment: backfill branch focus_world_id: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("environment: backfill branch focus_world_id: %w", err)
	}
	return n, nil
}

// mountWire is the persisted form of one mount; at is UTC microseconds.
type mountWire struct {
	Machine kernel.MachineID `json:"machine"`
	At      int64            `json:"at"`
}

func encodeMounts(ms []domain.Mount) (string, error) {
	w := make([]mountWire, 0, len(ms))
	for _, m := range ms {
		w = append(w, mountWire{Machine: m.Machine, At: m.AttachedAt.UnixMicro()})
	}
	b, err := json.Marshal(w)
	return string(b), err
}

func decodeMounts(s string) ([]domain.Mount, error) {
	var w []mountWire
	if err := json.Unmarshal([]byte(s), &w); err != nil {
		return nil, fmt.Errorf("mounts: %w", err)
	}
	var ms []domain.Mount
	for _, m := range w {
		ms = append(ms, domain.Mount{Machine: m.Machine, AttachedAt: time.UnixMicro(m.At).UTC()})
	}
	return ms, nil
}

func encodeStringSlice(xs []string) (string, error) {
	if xs == nil {
		return "[]", nil
	}
	b, err := json.Marshal(xs)
	return string(b), err
}

func decodeStringSlice(s, field string) ([]string, error) {
	if s == "" {
		return nil, nil
	}
	var xs []string
	if err := json.Unmarshal([]byte(s), &xs); err != nil {
		return nil, fmt.Errorf("%s: %w", field, err)
	}
	if len(xs) == 0 {
		return nil, nil
	}
	return xs, nil
}

func encodeMachineIDs(xs []kernel.MachineID) (string, error) {
	if xs == nil {
		return "[]", nil
	}
	b, err := json.Marshal(xs)
	return string(b), err
}

func decodeMachineIDs(s string) ([]kernel.MachineID, error) {
	if s == "" {
		return nil, nil
	}
	var xs []kernel.MachineID
	if err := json.Unmarshal([]byte(s), &xs); err != nil {
		return nil, fmt.Errorf("unmounted_machines: %w", err)
	}
	if len(xs) == 0 {
		return nil, nil
	}
	return xs, nil
}

// trees implements app.CrossSessionRepo on environment_cross_session_trees:
// a granted tree has a row.
type trees struct{ read, write run }

var _ app.CrossSessionRepo = trees{}

func (r trees) CrossSession(ctx context.Context, t kernel.TreeID) (bool, error) {
	var n int
	err := r.read(ctx, func(q query.Q) error {
		return q.QueryRow(`SELECT COUNT(*) FROM environment_cross_session_trees WHERE tree_id = ?`, string(t)).Scan(&n)
	})
	return n > 0, err
}

func (r trees) GrantCrossSession(ctx context.Context, t kernel.TreeID) error {
	return r.write(ctx, func(q query.Q) error {
		_, err := q.Exec(`INSERT INTO environment_cross_session_trees (tree_id) VALUES (?) ON CONFLICT DO NOTHING`, string(t))
		return err
	})
}

// DeleteTree removes a deleted tree's cross-session grant row. Idempotent.
func (r trees) DeleteTree(ctx context.Context, t kernel.TreeID) error {
	if t == "" {
		return nil
	}
	return r.write(ctx, func(q query.Q) error {
		_, err := q.Exec(`DELETE FROM environment_cross_session_trees WHERE tree_id = ?`, string(t))
		return err
	})
}
