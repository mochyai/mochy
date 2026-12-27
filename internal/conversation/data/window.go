package data

import (
	"context"
	"encoding/json"

	"github.com/mochyai/mochy/internal/conversation/domain"
	"github.com/mochyai/mochy/internal/kernel"
	"github.com/mochyai/mochy/internal/msg/wire"
	"github.com/mochyai/mochy/internal/store/query"
)

type prefixArg struct {
	B string     `json:"b"`
	U kernel.Seq `json:"u"`
}

func encodePrefixArgs(prefixes []domain.PrefixRef) (string, bool, error) {
	in := make([]prefixArg, 0, len(prefixes))
	for _, p := range prefixes {
		if p.UpTo >= 2 {
			in = append(in, prefixArg{B: string(p.Branch), U: p.UpTo})
		}
	}
	if len(in) == 0 {
		return "", false, nil
	}
	raw, err := json.Marshal(in)
	return string(raw), true, err
}

// ReadWindowNodes reads ONLY visible node entries (role <> 'injection') in
// [from, to] on b, skipping hidden injections and non-node entries in SQL.
func (r branches) ReadWindowNodes(_ context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	from = max(from, 2)
	if to < from {
		return nil, nil
	}
	rs, err := r.q.Query("SELECT l.seq, l.type, l.ver, l.data, l.at, n.num FROM conv_nodes n "+
		"JOIN conv_log l ON l.key = n.branch AND l.seq = n.seq "+
		"WHERE n.branch = ? AND n.seq >= ? AND n.seq <= ? AND n.role <> ? ORDER BY l.seq",
		b, from, to, wire.RoleInjection)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []domain.LogEntry
	for rs.Next() {
		var e domain.LogEntry
		var data []byte
		if err := rs.Scan(&e.Seq, &e.Raw.Type.Kind, &e.Raw.Type.Version, &data, &e.At, &e.No); err != nil {
			return nil, err
		}
		e.Raw.Body = data
		out = append(out, e)
	}
	return out, rs.Err()
}

// ReadContextEntriesDesc reads up to limit (unlimited when limit <= 0)
// context_epoch, context_delta, and legacy injection node entries on b in
// [from, to] in descending seq order.
func (r branches) ReadContextEntriesDesc(_ context.Context, b kernel.BranchID, from, to kernel.Seq, limit int) ([]domain.LogEntry, error) {
	from = max(from, 2)
	if to < from {
		return nil, nil
	}
	q := "SELECT l.seq, l.type, l.ver, l.data, l.at FROM conv_log l " +
		"LEFT JOIN conv_nodes n ON n.branch = l.key AND n.seq = l.seq " +
		"WHERE l.key = ? AND l.seq >= ? AND l.seq <= ? " +
		"AND (l.type IN (?, ?) OR (l.type = ? AND n.role = ?)) ORDER BY l.seq DESC"
	args := []any{b, from, to, wire.KindContextEpoch, wire.KindContextDelta, wire.KindNode, wire.RoleInjection}
	if limit > 0 {
		q += " LIMIT ?"
		args = append(args, limit)
	}
	rs, err := r.q.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []domain.LogEntry
	for rs.Next() {
		var e domain.LogEntry
		var data []byte
		if err := rs.Scan(&e.Seq, &e.Raw.Type.Kind, &e.Raw.Type.Version, &data, &e.At); err != nil {
			return nil, err
		}
		e.Raw.Body = data
		out = append(out, e)
	}
	return out, rs.Err()
}

// ReadContextDeltas reads context_delta and legacy injection node entries on b
// in [from, to] in ascending seq order.
func (r branches) ReadContextDeltas(_ context.Context, b kernel.BranchID, from, to kernel.Seq) ([]domain.LogEntry, error) {
	from = max(from, 2)
	if to < from {
		return nil, nil
	}
	rs, err := r.q.Query("SELECT l.seq, l.type, l.ver, l.data, l.at FROM conv_log l "+
		"LEFT JOIN conv_nodes n ON n.branch = l.key AND n.seq = l.seq "+
		"WHERE l.key = ? AND l.seq >= ? AND l.seq <= ? "+
		"AND (l.type = ? OR (l.type = ? AND n.role = ?)) ORDER BY l.seq ASC",
		b, from, to, wire.KindContextDelta, wire.KindNode, wire.RoleInjection)
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []domain.LogEntry
	for rs.Next() {
		var e domain.LogEntry
		var data []byte
		if err := rs.Scan(&e.Seq, &e.Raw.Type.Kind, &e.Raw.Type.Version, &data, &e.At); err != nil {
			return nil, err
		}
		e.Raw.Body = data
		out = append(out, e)
	}
	return out, rs.Err()
}

// SumUsageBefore aggregates assistant token usage across prefixes strictly
// before a tail window in one SQL query without transferring bodies to Go.
func (r branches) SumUsageBefore(_ context.Context, prefixes []domain.PrefixRef) (domain.UsageSummary, error) {
	arg, ok, err := encodePrefixArgs(prefixes)
	if err != nil || !ok {
		return domain.UsageSummary{}, err
	}
	pgSQL := `WITH prefixes AS (
		SELECT x->>'b' AS branch, CAST(x->>'u' AS bigint) AS up_to
		FROM jsonb_array_elements(CAST(? AS jsonb)) AS x
	),
	parsed AS (
		SELECT
			COALESCE(CAST(j.u->>'input' AS bigint), 0) AS inp,
			COALESCE(CAST(j.u->>'output' AS bigint), 0) AS outp,
			COALESCE(CAST(j.u->>'cache_read' AS bigint), 0) AS cache_r,
			COALESCE(CAST(j.u->>'generated_images' AS bigint), 0) AS gen_img
		FROM prefixes p
		JOIN conv_nodes n ON n.branch = p.branch AND n.seq >= 2 AND n.seq <= p.up_to AND n.role = ?
		JOIN conv_log l ON l.key = n.branch AND l.seq = n.seq
		CROSS JOIN LATERAL (
			SELECT replace(convert_from(l.data, 'UTF8'), '\u0000', '\ufffd')::json -> 'usage' AS u
		) j
		WHERE l.data IS NOT NULL AND j.u IS NOT NULL AND json_typeof(j.u) = 'object'
	)
	SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN inp > 0 THEN inp ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN outp > 0 THEN outp ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN cache_r > 0 THEN cache_r ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN gen_img > 0 THEN gen_img ELSE 0 END), 0)
	FROM parsed
	WHERE inp > 0 OR outp > 0 OR gen_img > 0`

	sqliteSQL := `WITH prefixes AS (
		SELECT json_extract(value, '$.b') AS branch, CAST(json_extract(value, '$.u') AS INTEGER) AS up_to
		FROM json_each(?)
	),
	parsed AS (
		SELECT
			COALESCE(CAST(json_extract(CAST(l.data AS TEXT), '$.usage.input') AS INTEGER), 0) AS inp,
			COALESCE(CAST(json_extract(CAST(l.data AS TEXT), '$.usage.output') AS INTEGER), 0) AS outp,
			COALESCE(CAST(json_extract(CAST(l.data AS TEXT), '$.usage.cache_read') AS INTEGER), 0) AS cache_r,
			COALESCE(CAST(json_extract(CAST(l.data AS TEXT), '$.usage.generated_images') AS INTEGER), 0) AS gen_img
		FROM prefixes p
		JOIN conv_nodes n ON n.branch = p.branch AND n.seq >= 2 AND n.seq <= p.up_to AND n.role = ?
		JOIN conv_log l ON l.key = n.branch AND l.seq = n.seq
		WHERE l.data IS NOT NULL AND json_type(CAST(l.data AS TEXT), '$.usage') = 'object'
	)
	SELECT
		COUNT(*),
		COALESCE(SUM(CASE WHEN inp > 0 THEN inp ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN outp > 0 THEN outp ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN cache_r > 0 THEN cache_r ELSE 0 END), 0),
		COALESCE(SUM(CASE WHEN gen_img > 0 THEN gen_img ELSE 0 END), 0)
	FROM parsed
	WHERE inp > 0 OR outp > 0 OR gen_img > 0`

	var (
		rounds, inp, outp, cacheRead, genImg int64
	)
	if err := r.q.QueryRow(query.Pick(r.db.Engine(), pgSQL, sqliteSQL), arg, wire.RoleAssistant).
		Scan(&rounds, &inp, &outp, &cacheRead, &genImg); err != nil {
		return domain.UsageSummary{}, err
	}
	return domain.UsageSummary{
		Rounds:          int(rounds),
		Input:           inp,
		Output:          outp,
		CacheRead:       cacheRead,
		GeneratedImages: int(genImg),
	}, nil
}

// ReadNodesByID fetches ONLY the visible non-injection nodes matching ids that
// lie within prefixes, enforcing prefix path isolation in SQL.
func (r branches) ReadNodesByID(_ context.Context, prefixes []domain.PrefixRef, ids []kernel.NodeID) ([]domain.AncestorNode, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	pArg, ok, err := encodePrefixArgs(prefixes)
	if err != nil || !ok {
		return nil, err
	}
	idStrs := make([]string, len(ids))
	for i, id := range ids {
		idStrs[i] = string(id)
	}
	idRaw, err := json.Marshal(idStrs)
	if err != nil {
		return nil, err
	}
	pgSQL := `WITH prefixes AS (
		SELECT x->>'b' AS branch, CAST(x->>'u' AS bigint) AS up_to
		FROM jsonb_array_elements(CAST(? AS jsonb)) AS x
	)
	SELECT n.branch, n.seq, l.type, l.ver, l.data
	FROM prefixes p
	JOIN conv_nodes n ON n.branch = p.branch AND n.seq >= 2 AND n.seq <= p.up_to AND n.role <> ?
	JOIN conv_log l ON l.key = n.branch AND l.seq = n.seq
	WHERE n.id = ANY(ARRAY(SELECT jsonb_array_elements_text(CAST(? AS jsonb))))`

	sqliteSQL := `WITH prefixes AS (
		SELECT json_extract(value, '$.b') AS branch, CAST(json_extract(value, '$.u') AS INTEGER) AS up_to
		FROM json_each(?)
	)
	SELECT n.branch, n.seq, l.type, l.ver, l.data
	FROM prefixes p
	JOIN conv_nodes n ON n.branch = p.branch AND n.seq >= 2 AND n.seq <= p.up_to AND n.role <> ?
	JOIN conv_log l ON l.key = n.branch AND l.seq = n.seq
	WHERE n.id IN (SELECT value FROM json_each(?))`

	rs, err := r.q.Query(query.Pick(r.db.Engine(), pgSQL, sqliteSQL), pArg, wire.RoleInjection, string(idRaw))
	if err != nil {
		return nil, err
	}
	defer rs.Close()
	var out []domain.AncestorNode
	for rs.Next() {
		var (
			ref  wire.NodeRef
			kind string
			ver  int
			data []byte
		)
		if err := rs.Scan(&ref.Branch, &ref.Seq, &kind, &ver, &data); err != nil {
			return nil, err
		}
		e, err := wire.Upcast(wire.RawEntry{Type: wire.EntryType{Kind: kind, Version: ver}, Body: json.RawMessage(data)})
		if err != nil {
			return nil, err
		}
		if n, ok := e.(wire.Node); ok {
			out = append(out, domain.AncestorNode{Ref: ref, Node: n})
		}
	}
	return out, rs.Err()
}
