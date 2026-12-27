package data

import (
	"encoding/json"
	"errors"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/memory/app"
	"github.com/mochyai/mochy/internal/store"
)

type threads struct{ tx store.Tx }

var _ app.ThreadsRepo = threads{}

func (t threads) Get(o kernel.OwnerID, b kernel.BranchID) (app.Thread, bool, error) {
	return state{tx: t.tx}.Thread(o, b)
}

func (t threads) List(o kernel.OwnerID) ([]app.Thread, error) {
	return state{tx: t.tx}.ListLegacyThreads(o)
}

func (t threads) DeleteBranches(o kernel.OwnerID, branches []kernel.BranchID) error {
	return state{tx: t.tx}.DeleteBranchThreads(o, branches)
}

const threadCols = `owner, branch, source, mode, delegate, context`

func scanThread(sc interface{ Scan(...any) error }) (app.Thread, error) {
	var (
		t   app.Thread
		ctx *string
	)
	if err := sc.Scan(&t.Owner, &t.Branch, &t.Source, &t.Mode, &t.Delegate, &ctx); err != nil {
		return t, err
	}
	if ctx != nil {
		t.Context = []string{}
		if err := json.Unmarshal([]byte(*ctx), &t.Context); err != nil {
			return t, err
		}
	}
	return t, nil
}

func (r state) Thread(o kernel.OwnerID, b kernel.BranchID) (app.Thread, bool, error) {
	t, err := scanThread(r.q().QueryRow(`SELECT `+threadCols+` FROM memory_threads WHERE owner = ? AND branch = ?`, string(o), string(b)))
	if errors.Is(err, store.ErrNotFound) {
		return app.Thread{}, false, nil
	}
	return t, err == nil, wrap("read thread", err)
}

func (r state) ListLegacyThreads(o kernel.OwnerID) ([]app.Thread, error) {
	rows, err := r.q().Query(`SELECT `+threadCols+` FROM memory_threads WHERE owner = ? ORDER BY branch ASC`, string(o))
	if err != nil {
		return nil, wrap("list legacy threads", err)
	}
	defer rows.Close()
	var out []app.Thread
	for rows.Next() {
		t, err := scanThread(rows)
		if err != nil {
			return nil, wrap("scan legacy thread", err)
		}
		out = append(out, t)
	}
	return out, wrap("list legacy threads", rows.Err())
}

// LegacyDisabledBranches reports which of branches carry a legacy
// memory_threads row with mode = 'disabled'. Kept in threads.go alongside the
// other memory_threads queries while bound via V2Store's read snapshot.
func (s *V2Store) LegacyDisabledBranches(o kernel.OwnerID, branches []kernel.BranchID) (map[kernel.BranchID]bool, error) {
	out := make(map[kernel.BranchID]bool)
	if len(branches) == 0 {
		return out, nil
	}
	args := make([]any, 0, 1+len(branches))
	args = append(args, string(o))
	marks := make([]string, len(branches))
	for i, b := range branches {
		marks[i] = "?"
		args = append(args, string(b))
	}
	rows, err := s.q().Query(
		`SELECT branch FROM memory_threads WHERE owner = ? AND mode = 'disabled' AND branch IN (`+strings.Join(marks, ",")+`)`,
		args...,
	)
	if err != nil {
		return nil, wrap("list legacy disabled branches", err)
	}
	defer rows.Close()
	for rows.Next() {
		var b string
		if err := rows.Scan(&b); err != nil {
			return nil, wrap("scan legacy disabled branch", err)
		}
		out[kernel.BranchID(b)] = true
	}
	return out, wrap("iterate legacy disabled branches", rows.Err())
}

// DeleteBranchThreads removes legacy memory_threads rows for permanently purged
// branches of owner.
func (r state) DeleteBranchThreads(o kernel.OwnerID, branches []kernel.BranchID) error {
	if len(branches) == 0 {
		return nil
	}
	args := make([]any, 0, 1+len(branches))
	args = append(args, string(o))
	marks := make([]string, len(branches))
	for i, b := range branches {
		marks[i] = "?"
		args = append(args, string(b))
	}
	_, err := r.q().Exec(
		`DELETE FROM memory_threads WHERE owner = ? AND branch IN (`+strings.Join(marks, ",")+`)`,
		args...,
	)
	return wrap("delete branch threads", err)
}
