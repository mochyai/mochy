package data

import (
	"cmp"
	"encoding/json"
	"iter"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/domain"
	"github.com/mochyai/mochy/internal/store/query"
)

// Logs implements app.LogRepo on the owner's <table> and <table>_heads.
// Every method validates table before splicing it into SQL.
type Logs struct{ e store.Engine }

// insertChunk keeps one multi-row INSERT well under both engines'
// parameter limits.
const insertChunk = 500

func (l Logs) CreateHead(tx query.Q, table, key, fenceKey string, head kernel.Seq) (bool, error) {
	if err := domain.ValidTable(table); err != nil {
		return false, err
	}
	r, err := tx.Exec("INSERT INTO "+table+"_heads (key, head, fence_key) VALUES (?, ?, ?) ON CONFLICT (key) DO NOTHING",
		key, head, fenceKey)
	return affected(r, err)
}

func (l Logs) Heads(q query.Q, table string, keys []string) (map[string]domain.StreamState, error) {
	if err := domain.ValidTable(table); err != nil {
		return nil, err
	}
	where, arg := "key = ?", any(nil)
	if len(keys) == 1 {
		arg = keys[0]
	} else {
		if !slices.IsSorted(keys) {
			keys = slices.Clone(keys)
			slices.Sort(keys)
		}
		where, arg = keyInSQL(l.e, "key"), jsonKeys(keys)
	}
	rs, err := q.Query("SELECT key, head, fence_key FROM "+table+"_heads WHERE "+where, arg)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	out := make(map[string]domain.StreamState, len(keys))
	for rs.Next() {
		var s domain.StreamState
		if err := rs.Scan(&s.Key, &s.Head, &s.FenceKey); err != nil {
			return nil, err
		}
		out[s.Key] = s
	}
	return out, rs.Err()
}

type advanceRow struct {
	K string     `json:"k"`
	F kernel.Seq `json:"f"`
	T kernel.Seq `json:"t"`
}

// Advance CASes every head in one statement; a head another writer moved
// matches no row and is missing from the result. Rows are sorted and locked
// by key order on PostgreSQL so multi-stream appends never deadlock.
func (l Logs) Advance(tx query.Q, table string, adv []domain.Advance) (map[string]bool, error) {
	if err := domain.ValidTable(table); err != nil {
		return nil, err
	}
	if len(adv) == 0 {
		return map[string]bool{}, nil
	}
	in := make([]advanceRow, len(adv))
	for i, a := range adv {
		in[i] = advanceRow{K: a.Key, F: a.From, T: a.To}
	}
	slices.SortFunc(in, func(a, b advanceRow) int { return cmp.Compare(a.K, b.K) })
	b, err := json.Marshal(in)
	if err != nil {
		return nil, err
	}
	heads := table + "_heads"
	pgSQL := "WITH v AS (SELECT x->>'k' AS vk, CAST(x->>'f' AS bigint) AS vf, CAST(x->>'t' AS bigint) AS vt " +
		"FROM jsonb_array_elements(CAST(? AS jsonb)) AS x), " +
		"locked AS (SELECT h.key, v.vf, v.vt FROM " + heads + " h JOIN v ON h.key = v.vk ORDER BY h.key FOR UPDATE OF h) " +
		"UPDATE " + heads + " SET head = locked.vt FROM locked WHERE " + heads + ".key = locked.key AND " + heads + ".head = locked.vf RETURNING " + heads + ".key"
	sqliteSQL := "UPDATE " + heads + " SET head = v.vt FROM (" +
		"SELECT json_extract(value, '$.k') AS vk, json_extract(value, '$.f') AS vf, json_extract(value, '$.t') AS vt FROM json_each(?)" +
		") AS v WHERE " + heads + ".key = v.vk AND " + heads + ".head = v.vf RETURNING key"
	rs, err := tx.Query(query.Pick(l.e, pgSQL, sqliteSQL), string(b))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	moved := make(map[string]bool, len(adv))
	for rs.Next() {
		var k string
		if err := rs.Scan(&k); err != nil {
			return nil, err
		}
		moved[k] = true
	}
	return moved, rs.Err()
}

func (l Logs) Insert(tx query.Q, table string, rows []domain.KeyedEvent) error {
	if err := domain.ValidTable(table); err != nil {
		return err
	}
	for len(rows) > 0 {
		n := min(len(rows), insertChunk)
		if err := l.insert(tx, table, rows[:n]); err != nil {
			return err
		}
		rows = rows[n:]
	}
	return nil
}

func (l Logs) insert(tx query.Q, table string, rows []domain.KeyedEvent) error {
	var b strings.Builder
	b.WriteString("INSERT INTO " + table + " (key, seq, type, ver, data, at) VALUES ")
	args := make([]any, 0, 6*len(rows))
	for i, r := range rows {
		if i > 0 {
			b.WriteString(", ")
		}
		args = append(args, r.Key, r.Seq, r.Type, int64(r.Ver), r.Data)
		if r.At.IsZero() {
			b.WriteString("(?, ?, ?, ?, ?, " + nowSQL(l.e) + ")")
			continue
		}
		b.WriteString("(?, ?, ?, ?, ?, ?)")
		args = append(args, r.At)
	}
	_, err := tx.Exec(b.String(), args...)
	return err
}

func (l Logs) Range(q query.Q, table, key string, after, upTo kernel.Seq) iter.Seq2[store.Record, error] {
	return func(yield func(store.Record, error) bool) {
		if err := domain.ValidTable(table); err != nil {
			yield(store.Record{}, err)
			return
		}
		query, args := "SELECT seq, type, ver, data, at FROM "+table+" WHERE key = ? AND seq > ?", []any{key, after}
		if upTo > 0 {
			query, args = query+" AND seq <= ?", append(args, upTo)
		}
		rs, err := q.Query(query+" ORDER BY seq", args...)
		if err != nil {
			yield(store.Record{}, err)
			return
		}
		defer rs.Close()
		for rs.Next() {
			var r store.Record
			if err := rs.Scan(&r.Seq, &r.Type, &r.Ver, &r.Data, &r.At); err != nil {
				yield(store.Record{}, err)
				return
			}
			if !yield(r, nil) {
				return
			}
		}
		if err := rs.Err(); err != nil {
			yield(store.Record{}, err)
		}
	}
}
