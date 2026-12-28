package data

import (
	"cmp"
	"encoding/json"
	"iter"
	"slices"
	"strings"
	"unicode/utf8"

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

func hasUnsafePGText(s string) bool {
	return !utf8.ValidString(s) || strings.ContainsRune(s, 0)
}

func hasUnsafePGRows(rows []domain.KeyedEvent) bool {
	for _, r := range rows {
		if hasUnsafePGText(r.Type) {
			return true
		}
	}
	return false
}

func hasUnsafePGKeys(keys []string) bool {
	for _, k := range keys {
		if hasUnsafePGText(k) {
			return true
		}
	}
	return false
}

func hasUnsafePGAdvKeys(adv []domain.Advance) bool {
	for _, a := range adv {
		if hasUnsafePGText(a.Key) {
			return true
		}
	}
	return false
}

func (l Logs) Create(tx query.Q, table, key, fenceKey string, head kernel.Seq, rows []domain.KeyedEvent) (bool, error) {
	if err := domain.ValidTable(table); err != nil {
		return false, err
	}
	if l.e == store.EnginePG && len(rows) > 0 && len(rows) <= insertChunk && !hasUnsafePGRows(rows) {
		return l.createPG(tx, table, key, fenceKey, head, rows)
	}
	r, err := tx.Exec("INSERT INTO "+table+"_heads (key, head, fence_key) VALUES (?, ?, ?) ON CONFLICT (key) DO NOTHING",
		key, head, fenceKey)
	created, err := affected(r, err)
	if err != nil || !created || len(rows) == 0 {
		return created, err
	}
	return true, l.insertAll(tx, table, rows)
}

func (l Logs) createPG(tx query.Q, table, key, fenceKey string, head kernel.Seq, rows []domain.KeyedEvent) (bool, error) {
	var b strings.Builder
	b.WriteString("WITH h AS (INSERT INTO " + table + "_heads (key, head, fence_key) VALUES (?, ?, ?) ON CONFLICT (key) DO NOTHING RETURNING key), " +
		"ins AS (INSERT INTO " + table + " (key, seq, type, ver, data, at) SELECT h.key, v.seq, v.type, v.ver, v.data, v.at FROM h CROSS JOIN (VALUES ")
	args := make([]any, 0, 3+5*len(rows))
	args = append(args, key, head, fenceKey)
	for i, r := range rows {
		if i > 0 {
			b.WriteString(", ")
		}
		args = append(args, r.Seq, r.Type, int64(r.Ver), r.Data)
		if r.At.IsZero() {
			b.WriteString("(CAST(? AS bigint), CAST(? AS text), CAST(? AS integer), CAST(? AS bytea), " + nowSQL(l.e) + ")")
		} else {
			b.WriteString("(CAST(? AS bigint), CAST(? AS text), CAST(? AS integer), CAST(? AS bytea), CAST(? AS timestamptz))")
			args = append(args, r.At)
		}
	}
	b.WriteString(") AS v(seq, type, ver, data, at)) SELECT count(*) FROM h")
	var n int64
	if err := tx.QueryRow(b.String(), args...).Scan(&n); err != nil {
		return false, err
	}
	return n == 1, nil
}

func (l Logs) Heads(q query.Q, table string, keys []string) (map[string]domain.StreamState, error) {
	if err := domain.ValidTable(table); err != nil {
		return nil, err
	}
	var (
		where string
		args  []any
	)
	if len(keys) == 1 {
		where, args = "key = ?", []any{keys[0]}
	} else {
		if !slices.IsSorted(keys) {
			keys = slices.Clone(keys)
			slices.Sort(keys)
		}
		if hasUnsafePGKeys(keys) {
			// Avoid json.Marshal silently replacing invalid UTF-8 with U+FFFD
			// and accidentally matching an unrelated stream key on either engine.
			where = "key IN (" + strings.TrimSuffix(strings.Repeat("?, ", len(keys)), ", ") + ")"
			args = make([]any, len(keys))
			for i, k := range keys {
				args[i] = k
			}
		} else {
			where, args = keyInSQL(l.e, "key"), []any{jsonKeys(keys)}
		}
	}
	rs, err := q.Query("SELECT key, head, fence_key FROM "+table+"_heads WHERE "+where, args...)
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

// fenceCondSQL builds the fence predicate on col and appends its optional
// bind argument (0 args when owned is empty, 1 arg otherwise).
func (l Logs) fenceCondSQL(col string, owned []string, args []any) (string, []any) {
	switch len(owned) {
	case 0:
		return col + " = ''", args
	case 1:
		return "(" + col + " = '' OR " + col + " = ?)", append(args, owned[0])
	default:
		return "(" + col + " = '' OR " + keyInSQL(l.e, col) + ")", append(args, jsonKeys(owned))
	}
}

// AppendFenced CASes every head under ownedFences and inserts rows for the
// advanced streams. On PostgreSQL, batches up to insertChunk execute in a
// single writable CTE; multi-stream batches sort and lock heads in key order
// to prevent deadlocks. On SQLite (or huge batches), it advances heads then
// inserts rows for moved keys only.
func (l Logs) AppendFenced(tx query.Q, table string, adv []domain.Advance, rows []domain.KeyedEvent, ownedFences []string) (map[string]string, error) {
	if err := domain.ValidTable(table); err != nil {
		return nil, err
	}
	if len(adv) == 0 {
		return map[string]string{}, nil
	}
	if l.e == store.EnginePG && len(rows) <= insertChunk {
		return l.appendFencedPG(tx, table, adv, rows, ownedFences)
	}
	moved, err := l.advanceFenced(tx, table, adv, ownedFences)
	if err != nil || len(moved) == 0 {
		return moved, err
	}
	filtered := rows
	if len(moved) < len(adv) {
		filtered = make([]domain.KeyedEvent, 0, len(rows))
		for _, r := range rows {
			if _, ok := moved[r.Key]; ok {
				filtered = append(filtered, r)
			}
		}
	}
	if len(filtered) > 0 {
		if err := l.insertAll(tx, table, filtered); err != nil {
			return nil, err
		}
	}
	return moved, nil
}

func (l Logs) appendFencedPG(tx query.Q, table string, adv []domain.Advance, rows []domain.KeyedEvent, ownedFences []string) (map[string]string, error) {
	heads := table + "_heads"
	var b strings.Builder
	args := make([]any, 0, 5+6*len(rows))
	if len(adv) == 1 {
		a := adv[0]
		args = append(args, a.To, a.Key, a.From)
		var fcond string
		fcond, args = l.fenceCondSQL("fence_key", ownedFences, args)
		b.WriteString("WITH adv AS (UPDATE " + heads + " SET head = ? WHERE key = ? AND head = ? AND " + fcond + " RETURNING key, fence_key), " +
			"ins AS (INSERT INTO " + table + " (key, seq, type, ver, data, at) SELECT adv.key, v.seq, v.type, v.ver, v.data, v.at FROM adv CROSS JOIN (VALUES ")
		for i, r := range rows {
			if i > 0 {
				b.WriteString(", ")
			}
			args = append(args, r.Seq, r.Type, int64(r.Ver), r.Data)
			if r.At.IsZero() {
				b.WriteString("(CAST(? AS bigint), CAST(? AS text), CAST(? AS integer), CAST(? AS bytea), " + nowSQL(l.e) + ")")
			} else {
				b.WriteString("(CAST(? AS bigint), CAST(? AS text), CAST(? AS integer), CAST(? AS bytea), CAST(? AS timestamptz))")
				args = append(args, r.At)
			}
		}
		b.WriteString(") AS v(seq, type, ver, data, at)) SELECT key, fence_key FROM adv")
	} else {
		in := make([]advanceRow, len(adv))
		for i, a := range adv {
			in[i] = advanceRow{K: a.Key, F: a.From, T: a.To}
		}
		slices.SortFunc(in, func(a, b advanceRow) int { return cmp.Compare(a.K, b.K) })
		if hasUnsafePGAdvKeys(adv) {
			// Avoid json.Marshal mangling invalid UTF-8 keys into U+FFFD.
			b.WriteString("WITH v(vk, vf, vt) AS (VALUES ")
			for i, a := range in {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString("(CAST(? AS text), CAST(? AS bigint), CAST(? AS bigint))")
				args = append(args, a.K, a.F, a.T)
			}
			b.WriteString("), ")
		} else {
			raw, err := json.Marshal(in)
			if err != nil {
				return nil, err
			}
			args = append(args, string(raw))
			b.WriteString("WITH v AS (SELECT x->>'k' AS vk, CAST(x->>'f' AS bigint) AS vf, CAST(x->>'t' AS bigint) AS vt " +
				"FROM jsonb_array_elements(CAST(? AS jsonb)) AS x), ")
		}
		var fcondLocked, fcondAdv string
		fcondLocked, args = l.fenceCondSQL("h.fence_key", ownedFences, args)
		fcondAdv, args = l.fenceCondSQL(heads+".fence_key", ownedFences, args)
		b.WriteString("locked AS (SELECT h.key, v.vf, v.vt FROM " + heads + " h JOIN v ON h.key = v.vk WHERE h.head = v.vf AND " + fcondLocked + " ORDER BY h.key FOR UPDATE OF h), " +
			"adv AS (UPDATE " + heads + " SET head = locked.vt FROM locked WHERE " + heads + ".key = locked.key AND " + heads + ".head = locked.vf AND " + fcondAdv + " RETURNING " + heads + ".key, " + heads + ".fence_key), " +
			"ins AS (INSERT INTO " + table + " (key, seq, type, ver, data, at) SELECT r.key, r.seq, r.type, r.ver, r.data, r.at FROM adv JOIN (VALUES ")
		for i, r := range rows {
			if i > 0 {
				b.WriteString(", ")
			}
			args = append(args, r.Key, r.Seq, r.Type, int64(r.Ver), r.Data)
			if r.At.IsZero() {
				b.WriteString("(CAST(? AS text), CAST(? AS bigint), CAST(? AS text), CAST(? AS integer), CAST(? AS bytea), " + nowSQL(l.e) + ")")
			} else {
				b.WriteString("(CAST(? AS text), CAST(? AS bigint), CAST(? AS text), CAST(? AS integer), CAST(? AS bytea), CAST(? AS timestamptz))")
				args = append(args, r.At)
			}
		}
		b.WriteString(") AS r(key, seq, type, ver, data, at) ON r.key = adv.key) SELECT key, fence_key FROM adv")
	}
	rs, err := tx.Query(b.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	moved := make(map[string]string, len(adv))
	for rs.Next() {
		var k, fk string
		if err := rs.Scan(&k, &fk); err != nil {
			return nil, err
		}
		moved[k] = fk
	}
	return moved, rs.Err()
}

func (l Logs) advanceFenced(tx query.Q, table string, adv []domain.Advance, ownedFences []string) (map[string]string, error) {
	heads := table + "_heads"
	if len(adv) == 1 {
		a := adv[0]
		args := []any{a.To, a.Key, a.From}
		var fcond string
		fcond, args = l.fenceCondSQL("fence_key", ownedFences, args)
		rs, err := tx.Query("UPDATE "+heads+" SET head = ? WHERE key = ? AND head = ? AND "+fcond+" RETURNING key, fence_key", args...)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		moved := make(map[string]string, 1)
		for rs.Next() {
			var k, fk string
			if err := rs.Scan(&k, &fk); err != nil {
				return nil, err
			}
			moved[k] = fk
		}
		return moved, rs.Err()
	}
	in := make([]advanceRow, len(adv))
	for i, a := range adv {
		in[i] = advanceRow{K: a.Key, F: a.From, T: a.To}
	}
	slices.SortFunc(in, func(a, b advanceRow) int { return cmp.Compare(a.K, b.K) })
	if l.e == store.EnginePG {
		var (
			b    strings.Builder
			args []any
		)
		if hasUnsafePGAdvKeys(adv) {
			b.WriteString("WITH v(vk, vf, vt) AS (VALUES ")
			for i, a := range in {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString("(CAST(? AS text), CAST(? AS bigint), CAST(? AS bigint))")
				args = append(args, a.K, a.F, a.T)
			}
			b.WriteString("), ")
		} else {
			raw, err := json.Marshal(in)
			if err != nil {
				return nil, err
			}
			args = append(args, string(raw))
			b.WriteString("WITH v AS (SELECT x->>'k' AS vk, CAST(x->>'f' AS bigint) AS vf, CAST(x->>'t' AS bigint) AS vt " +
				"FROM jsonb_array_elements(CAST(? AS jsonb)) AS x), ")
		}
		var fcondLocked, fcondAdv string
		fcondLocked, args = l.fenceCondSQL("h.fence_key", ownedFences, args)
		fcondAdv, args = l.fenceCondSQL(heads+".fence_key", ownedFences, args)
		b.WriteString("locked AS (SELECT h.key, v.vf, v.vt FROM " + heads + " h JOIN v ON h.key = v.vk WHERE h.head = v.vf AND " + fcondLocked + " ORDER BY h.key FOR UPDATE OF h) " +
			"UPDATE " + heads + " SET head = locked.vt FROM locked WHERE " + heads + ".key = locked.key AND " + heads + ".head = locked.vf AND " + fcondAdv + " RETURNING " + heads + ".key, " + heads + ".fence_key")
		rs, err := tx.Query(b.String(), args...)
		if err != nil {
			return nil, err
		}
		defer rs.Close()
		moved := make(map[string]string, len(adv))
		for rs.Next() {
			var k, fk string
			if err := rs.Scan(&k, &fk); err != nil {
				return nil, err
			}
			moved[k] = fk
		}
		return moved, rs.Err()
	}
	var (
		sb   strings.Builder
		args []any
	)
	if hasUnsafePGAdvKeys(adv) {
		sb.WriteString("WITH v(vk, vf, vt) AS (VALUES ")
		for i, a := range in {
			if i > 0 {
				sb.WriteString(", ")
			}
			sb.WriteString("(?, ?, ?)")
			args = append(args, a.K, a.F, a.T)
		}
		sb.WriteString(") UPDATE " + heads + " SET head = v.vt FROM v WHERE " + heads + ".key = v.vk AND " + heads + ".head = v.vf AND ")
	} else {
		raw, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		args = []any{string(raw)}
		sb.WriteString("UPDATE " + heads + " SET head = v.vt FROM (" +
			"SELECT json_extract(value, '$.k') AS vk, json_extract(value, '$.f') AS vf, json_extract(value, '$.t') AS vt FROM json_each(?)" +
			") AS v WHERE " + heads + ".key = v.vk AND " + heads + ".head = v.vf AND ")
	}
	var fcond string
	fcond, args = l.fenceCondSQL(heads+".fence_key", ownedFences, args)
	sb.WriteString(fcond + " RETURNING " + heads + ".key, " + heads + ".fence_key")
	rs, err := tx.Query(sb.String(), args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	moved := make(map[string]string, len(adv))
	for rs.Next() {
		var k, fk string
		if err := rs.Scan(&k, &fk); err != nil {
			return nil, err
		}
		moved[k] = fk
	}
	return moved, rs.Err()
}

func (l Logs) insertAll(tx query.Q, table string, rows []domain.KeyedEvent) error {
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
