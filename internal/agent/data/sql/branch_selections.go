package sql

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/agent/app"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// branchSelections implements app.BranchSelections on one bound transaction
// or read snapshot.
type branchSelections struct {
	sn    store.Snapshot
	tx    store.Tx
	hints store.Hints
}

func (b branchSelections) Get(owner kernel.OwnerID, branch kernel.BranchID) (*app.BranchSelection, error) {
	var raw string
	var version, updatedNano int64
	err := query.Of(b.sn).QueryRow(
		`SELECT selection, version, updated_at FROM agent_branch_selections WHERE owner = ? AND branch = ?`,
		string(owner), string(branch),
	).Scan(&raw, &version, &updatedNano)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var sel app.RunSelection
	if err := json.Unmarshal([]byte(raw), &sel); err != nil {
		return nil, fmt.Errorf("agent: stored branch selection: %w", err)
	}
	return &app.BranchSelection{
		Owner:     owner,
		Branch:    branch,
		Selection: sel,
		Version:   version,
		UpdatedAt: time.Unix(0, updatedNano).UTC(),
	}, nil
}

func (b branchSelections) Save(s app.BranchSelection, expectedVersion int64) error {
	if b.tx == nil {
		return errReadOnlyTx
	}
	raw, err := json.Marshal(s.Selection)
	if err != nil {
		return err
	}
	updatedNano := s.UpdatedAt.UnixNano()
	var res query.Result
	if expectedVersion == 0 {
		res, err = query.Of(b.tx).Exec(
			`INSERT INTO agent_branch_selections (owner, branch, selection, version, updated_at) VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			string(s.Owner), string(s.Branch), string(raw), s.Version, updatedNano,
		)
	} else {
		res, err = query.Of(b.tx).Exec(
			`UPDATE agent_branch_selections SET selection = ?, version = ?, updated_at = ? WHERE owner = ? AND branch = ? AND version = ?`,
			string(raw), s.Version, updatedNano, string(s.Owner), string(s.Branch), expectedVersion,
		)
	}
	if err != nil {
		return err
	}
	if err := query.ExpectOne(res); err != nil {
		if errors.Is(err, store.ErrVersionConflict) {
			return domain.ErrConflict
		}
		return err
	}
	return publish(b.hints, b.tx, actdomain.PrefHint{
		Owner: s.Owner,
		Topic: topicBranchSelectionPrefix + string(s.Branch),
	})
}

func (b branchSelections) DeleteBranches(owner kernel.OwnerID, branches []kernel.BranchID) error {
	if b.tx == nil {
		return errReadOnlyTx
	}
	for _, br := range branches {
		if _, err := query.Of(b.tx).Exec(
			`DELETE FROM agent_branch_selections WHERE owner = ? AND branch = ?`,
			string(owner), string(br),
		); err != nil {
			return err
		}
	}
	return nil
}
