package sql

import (
	"errors"

	actdomain "github.com/mochyai/mochy/internal/activity/domain"
	"github.com/mochyai/mochy/internal/agent/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

// drafts implements app.Drafts on one bound transaction or read snapshot.
type drafts struct {
	sn    store.Snapshot
	tx    store.Tx
	hints store.Hints
}

var errReadOnlyTx = errors.New("agent: write on read-only snapshot")

func (d drafts) Get(owner kernel.OwnerID, tree kernel.TreeID) (*domain.Draft, error) {
	var kind, baseID, spec string
	var baseVersion, version int64
	err := query.Of(d.sn).QueryRow(`SELECT base_kind, base_id, base_version, spec, version FROM agent_drafts WHERE owner = ? AND tree = ?`,
		string(owner), string(tree)).Scan(&kind, &baseID, &baseVersion, &spec, &version)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	sp, err := decodeSpec(spec)
	if err != nil {
		return nil, err
	}
	dr, err := domain.RestoreDraft(domain.DraftSnapshot{Owner: owner, Tree: tree, Version: version, Spec: sp,
		Base: domain.PresetRef{Kind: domain.RefKind(kind), ID: domain.PresetID(baseID), Version: baseVersion}})
	if err != nil {
		return nil, err
	}
	return &dr, nil
}

func (d drafts) Save(dr domain.Draft, expectedVersion int64) error {
	if d.tx == nil {
		return errReadOnlyTx
	}
	spec, err := encodeSpec(dr.Spec())
	if err != nil {
		return err
	}
	b := dr.Base()
	var res query.Result
	if expectedVersion == 0 {
		res, err = query.Of(d.tx).Exec(`INSERT INTO agent_drafts (owner, tree, base_kind, base_id, base_version, spec, version) VALUES (?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
			string(dr.Owner()), string(dr.Tree()), string(b.Kind), string(b.ID), b.Version, spec, dr.Version())
	} else {
		res, err = query.Of(d.tx).Exec(`UPDATE agent_drafts SET base_kind = ?, base_id = ?, base_version = ?, spec = ?, version = ? WHERE owner = ? AND tree = ? AND version = ?`,
			string(b.Kind), string(b.ID), b.Version, spec, dr.Version(), string(dr.Owner()), string(dr.Tree()), expectedVersion)
	}
	if err != nil {
		return err
	}
	if err := query.ExpectOne(res); err != nil {
		if !errors.Is(err, store.ErrVersionConflict) {
			return err
		}
		if expectedVersion == 0 {
			return domain.ErrConflict
		}
		return d.missOrConflict(dr.Owner(), dr.Tree())
	}
	return d.changed(dr.Owner(), dr.Tree())
}

func (d drafts) Delete(owner kernel.OwnerID, tree kernel.TreeID, expectedVersion int64) error {
	if d.tx == nil {
		return errReadOnlyTx
	}
	if err := deleteDraft(d.tx, owner, tree, expectedVersion); err != nil {
		return err
	}
	return d.changed(owner, tree)
}

// DeleteTree removes every owner's draft of tree; a second call finds none.
func (d drafts) DeleteTree(tree kernel.TreeID) error {
	if d.tx == nil {
		return errReadOnlyTx
	}
	rows, err := query.Of(d.tx).Query(`DELETE FROM agent_drafts WHERE tree = ? RETURNING owner`, string(tree))
	if err != nil {
		return err
	}
	var owners []kernel.OwnerID
	for rows.Next() {
		var o string
		if err := rows.Scan(&o); err != nil {
			rows.Close()
			return err
		}
		owners = append(owners, kernel.OwnerID(o))
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, o := range owners {
		if err := d.changed(o, tree); err != nil {
			return err
		}
	}
	return nil
}

func (d drafts) changed(owner kernel.OwnerID, tree kernel.TreeID) error {
	return publish(d.hints, d.tx, actdomain.PrefHint{Owner: owner, Topic: topicDraft, Tree: tree})
}

func (d drafts) missOrConflict(owner kernel.OwnerID, tree kernel.TreeID) error {
	cur, err := d.Get(owner, tree)
	switch {
	case err != nil:
		return err
	case cur == nil:
		return domain.ErrDraftNotFound
	}
	return domain.ErrConflict
}

// deleteDraft removes the draft at expectedVersion: a missing draft is
// ErrDraftNotFound, another version ErrConflict.
func deleteDraft(tx store.Tx, owner kernel.OwnerID, tree kernel.TreeID, expectedVersion int64) error {
	res, err := query.Of(tx).Exec(`DELETE FROM agent_drafts WHERE owner = ? AND tree = ? AND version = ?`, string(owner), string(tree), expectedVersion)
	if err != nil {
		return err
	}
	if err := query.ExpectOne(res); err == nil || !errors.Is(err, store.ErrVersionConflict) {
		return err
	}
	return drafts{sn: tx, tx: tx}.missOrConflict(owner, tree)
}
