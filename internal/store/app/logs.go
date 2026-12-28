package app

import (
	"iter"
	"maps"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

// logs implements store.Logs on the owner's tables.
type logs struct {
	repo LogRepo
}

func (l logs) Create(st store.Tx, table, key, fenceKey string, evs []store.Event) (kernel.Seq, error) {
	t := txOf(st)
	s, rows := domain.CreateStream(key, fenceKey, evs)
	created, err := l.repo.Create(t, table, key, fenceKey, s.Head, rows)
	if err != nil {
		return 0, err
	}
	if !created {
		return 0, store.ErrStreamExists
	}
	return s.Head, nil
}

// Append judges every item on its own: a rejected item writes nothing and
// leaves the Tx usable. A hard error fails every item and the Tx, since
// part of the call may already be written. Single-stream and distinct-key
// batches execute in one statement on PostgreSQL (two on SQLite), falling
// back to Heads only for rejected streams.
func (l logs) Append(st store.Tx, table string, items []store.AppendItem) []store.AppendResult {
	t := txOf(st)
	res, err := l.append(t, table, items)
	if err != nil {
		t.abort(err)
		res = make([]store.AppendResult, len(items))
		for i := range res {
			res[i].Err = err
		}
	}
	return res
}

func (l logs) append(t *tx, table string, items []store.AppendItem) ([]store.AppendResult, error) {
	if len(items) == 0 {
		return nil, nil
	}
	if needsSplitBatch(t.engine, items) {
		return l.appendSplit(t, table, items)
	}
	results := make([]store.AppendResult, len(items))
	var (
		adv    []domain.Advance
		advIdx []int
		rows   []domain.KeyedEvent
	)
	for i, it := range items {
		if len(it.Events) == 0 {
			results[i] = store.AppendResult{Err: store.ErrEmptyAppend}
			continue
		}
		to := it.ExpectedSeq + kernel.Seq(len(it.Events))
		adv = append(adv, domain.Advance{Key: it.Key, From: it.ExpectedSeq, To: to})
		advIdx = append(advIdx, i)
		rows = append(rows, domain.Number(it.Key, it.ExpectedSeq, it.Events)...)
	}
	if len(adv) == 0 {
		return results, nil
	}
	moved, err := l.repo.AppendFenced(t, table, adv, rows, t.ownedFences())
	if err != nil {
		return nil, err
	}
	var (
		missedItems []store.AppendItem
		missedIdx   []int
		missedKeys  []string
	)
	for j, a := range adv {
		i := advIdx[j]
		if _, ok := moved[a.Key]; ok {
			results[i] = store.AppendResult{Head: a.To}
			continue
		}
		missedItems = append(missedItems, items[i])
		missedIdx = append(missedIdx, i)
		missedKeys = append(missedKeys, a.Key)
	}
	if len(missedKeys) > 0 {
		slices.Sort(missedKeys)
		heads, err := l.repo.Heads(t, table, missedKeys)
		if err != nil {
			return nil, err
		}
		diag := domain.SplitBatch(heads, t.fenceSet(heads), missedItems)
		for j, i := range missedIdx {
			err := diag.Results[j].Err
			if err == nil {
				// Never convert an unmoved item to success: a concurrent
				// READ COMMITTED commit could have moved head to ExpectedSeq
				// after the CAS missed.
				err = store.ErrSeqConflict
			}
			results[i] = store.AppendResult{Err: err}
		}
	}
	if t.fencedWrite == nil {
		for _, a := range adv {
			if fk, ok := moved[a.Key]; ok && fk != "" && t.declared[fk] {
				t.fencedWrite = &fencedHead{table: table, key: a.Key, from: a.From}
				break
			}
		}
	}
	return results, nil
}

// appendSplit preserves domain.SplitBatch's exact per-item semantics for
// batches containing duplicate non-empty keys or PG-unsafe text. Only keys
// from items with non-empty events are queried from Heads so an empty-events
// item with an invalid key still returns ErrEmptyAppend without aborting SQL.
func (l logs) appendSplit(t *tx, table string, items []store.AppendItem) ([]store.AppendResult, error) {
	var heads map[string]domain.StreamState
	if keys := sortedNonEmptyKeys(items); len(keys) > 0 {
		var err error
		heads, err = l.repo.Heads(t, table, keys)
		if err != nil {
			return nil, err
		}
	}
	b := domain.SplitBatch(heads, t.fenceSet(heads), items)
	if len(b.Advances) == 0 {
		return b.Results, nil
	}
	moved, err := l.repo.AppendFenced(t, table, b.Advances, b.Rows, t.ownedFences())
	if err != nil {
		return nil, err
	}
	// A head that did not move lost its CAS to a concurrent writer.
	for i, it := range items {
		if b.Results[i].Err == nil {
			if _, ok := moved[it.Key]; !ok {
				b.Results[i] = store.AppendResult{Err: store.ErrSeqConflict}
			}
		}
	}
	if t.fencedWrite == nil {
		for _, a := range b.Advances {
			if fk, ok := moved[a.Key]; ok && fk != "" && t.declared[fk] {
				t.fencedWrite = &fencedHead{table: table, key: a.Key, from: a.From}
				break
			}
		}
	}
	return b.Results, nil
}

func needsSplitBatch(e store.Engine, items []store.AppendItem) bool {
	if hasDuplicateNonEmptyKey(items) {
		return true
	}
	if e != store.EnginePG {
		return false
	}
	for _, it := range items {
		if len(it.Events) == 0 {
			continue
		}
		if !utf8.ValidString(it.Key) || strings.ContainsRune(it.Key, 0) {
			return true
		}
		for _, ev := range it.Events {
			if !utf8.ValidString(ev.Type) || strings.ContainsRune(ev.Type, 0) {
				return true
			}
		}
	}
	return false
}

func hasDuplicateNonEmptyKey(items []store.AppendItem) bool {
	if len(items) < 2 {
		return false
	}
	seen := make(map[string]struct{}, len(items))
	for _, it := range items {
		if len(it.Events) == 0 {
			continue
		}
		if _, dup := seen[it.Key]; dup {
			return true
		}
		seen[it.Key] = struct{}{}
	}
	return false
}

// sortedNonEmptyKeys returns the distinct keys of non-empty items in sorted
// order, so row locks are always taken in the same order and empty-event items
// never send unvalidated keys to Heads.
func sortedNonEmptyKeys(items []store.AppendItem) []string {
	set := make(map[string]bool, len(items))
	for _, it := range items {
		if len(it.Events) == 0 {
			continue
		}
		set[it.Key] = true
	}
	return slices.Sorted(maps.Keys(set))
}

func (l logs) Head(h store.Snapshot, table, key string) (kernel.Seq, string, error) {
	heads, err := l.repo.Heads(query.Of(h), table, []string{key})
	if err != nil {
		return 0, "", err
	}
	s, ok := heads[key]
	if !ok {
		return 0, "", store.ErrNotFound
	}
	return s.Head, s.FenceKey, nil
}

func (l logs) Range(h store.Snapshot, table, key string, after, upTo kernel.Seq) iter.Seq2[store.Record, error] {
	return l.repo.Range(query.Of(h), table, key, after, upTo)
}
