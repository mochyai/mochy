package storetest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func introspectSQLite(ctx context.Context, db store.DB, skipTables map[string]bool) (AppliedSchema, error) {
	out := AppliedSchema{Tables: map[string]TableSchema{}}
	err := db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
		q := query.Of(s)
		rows, err := q.Query(`SELECT name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
		if err != nil {
			return fmt.Errorf("sqlite tables: %w", err)
		}
		type sqliteTableDef struct {
			name string
			sql  string
		}
		var rawTables []sqliteTableDef
		for rows.Next() {
			var name, def string
			if err := rows.Scan(&name, &def); err != nil {
				rows.Close()
				return err
			}
			rawTables = append(rawTables, sqliteTableDef{name: name, sql: def})
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		// Discover external-content FTS5 virtual tables and skip ONLY each
		// FTS5 virtual table and its 5 SQLite shadow tables.
		type sqliteFTSDef struct {
			vtab         string
			contentTable string
			contentRowID string
			columns      []string
		}
		var ftsDefs []sqliteFTSDef
		ftsSkip := map[string]bool{}
		for _, rt := range rawTables {
			if cols, contentTbl, contentRowID, ok := parseSQLiteFTS5(rt.sql); ok {
				vtab := strings.ToLower(rt.name)
				ftsDefs = append(ftsDefs, sqliteFTSDef{
					vtab:         vtab,
					contentTable: contentTbl,
					contentRowID: contentRowID,
					columns:      cols,
				})
				for _, suffix := range []string{"", "_data", "_idx", "_content", "_docsize", "_config"} {
					ftsSkip[vtab+suffix] = true
				}
			}
		}

		var tables []string
		for _, rt := range rawTables {
			if skipTables[rt.name] || ftsSkip[strings.ToLower(rt.name)] {
				continue
			}
			tables = append(tables, rt.name)
		}

		triggersByTable := map[string][]string{}
		trows, err := q.Query(`SELECT tbl_name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'trigger'`)
		if err != nil {
			return fmt.Errorf("sqlite triggers: %w", err)
		}
		for trows.Next() {
			var tblName, def string
			if err := trows.Scan(&tblName, &def); err != nil {
				trows.Close()
				return err
			}
			key := strings.ToLower(tblName)
			triggersByTable[key] = append(triggersByTable[key], def)
		}
		if err := trows.Close(); err != nil {
			return err
		}
		if err := trows.Err(); err != nil {
			return err
		}

		idxSQL := map[string]string{}
		irows, err := q.Query(`SELECT name, COALESCE(sql, '') FROM sqlite_master WHERE type = 'index'`)
		if err != nil {
			return fmt.Errorf("sqlite index sql: %w", err)
		}
		for irows.Next() {
			var name, def string
			if err := irows.Scan(&name, &def); err != nil {
				irows.Close()
				return err
			}
			idxSQL[name] = def
		}
		if err := irows.Close(); err != nil {
			return err
		}
		if err := irows.Err(); err != nil {
			return err
		}

		for _, tbl := range tables {
			ts := TableSchema{Columns: map[string]ColumnSchema{}}
			crows, err := q.Query(`PRAGMA table_info(` + quoteIdent(tbl) + `)`)
			if err != nil {
				return fmt.Errorf("sqlite table_info(%s): %w", tbl, err)
			}
			type pkCol struct {
				ord  int
				name string
			}
			var pks []pkCol
			for crows.Next() {
				var (
					cid     int64
					name    string
					typ     string
					notNull int64
					dflt    any
					pk      int64
				)
				if err := crows.Scan(&cid, &name, &typ, &notNull, &dflt, &pk); err != nil {
					crows.Close()
					return err
				}
				colName := strings.ToLower(name)
				ts.Columns[colName] = ColumnSchema{
					Type:    normalizeSQLiteType(typ),
					NotNull: notNull != 0 || pk > 0,
				}
				if pk > 0 {
					pks = append(pks, pkCol{ord: int(pk), name: colName})
				}
			}
			if err := crows.Close(); err != nil {
				return err
			}
			if err := crows.Err(); err != nil {
				return err
			}
			slices.SortFunc(pks, func(a, b pkCol) int { return a.ord - b.ord })
			for _, p := range pks {
				ts.PrimaryKey = append(ts.PrimaryKey, p.name)
			}

			lrows, err := q.Query(`PRAGMA index_list(` + quoteIdent(tbl) + `)`)
			if err != nil {
				return fmt.Errorf("sqlite index_list(%s): %w", tbl, err)
			}
			type idxMeta struct {
				name    string
				unique  bool
				origin  string
				partial bool
			}
			var idxList []idxMeta
			for lrows.Next() {
				var (
					seq     int64
					name    string
					unique  int64
					origin  string
					partial int64
				)
				if err := lrows.Scan(&seq, &name, &unique, &origin, &partial); err != nil {
					lrows.Close()
					return err
				}
				if origin == "pk" {
					continue
				}
				idxList = append(idxList, idxMeta{
					name:    name,
					unique:  unique != 0,
					origin:  origin,
					partial: partial != 0 || hasWhereClause(idxSQL[name]),
				})
			}
			if err := lrows.Close(); err != nil {
				return err
			}
			if err := lrows.Err(); err != nil {
				return err
			}
			for _, im := range idxList {
				iirows, err := q.Query(`PRAGMA index_info(` + quoteIdent(im.name) + `)`)
				if err != nil {
					return fmt.Errorf("sqlite index_info(%s): %w", im.name, err)
				}
				var cols []string
				for iirows.Next() {
					var (
						seqno int64
						cid   int64
						cname *string
					)
					if err := iirows.Scan(&seqno, &cid, &cname); err != nil {
						iirows.Close()
						return err
					}
					if cname != nil {
						cols = append(cols, strings.ToLower(*cname))
					} else {
						cols = append(cols, "<expr>")
					}
				}
				if err := iirows.Close(); err != nil {
					return err
				}
				if err := iirows.Err(); err != nil {
					return err
				}
				ts.Indexes = append(ts.Indexes, IndexSchema{
					Name:    strings.ToLower(im.name),
					Unique:  im.unique,
					Columns: cols,
					Partial: im.partial,
				})
			}

			frows, err := q.Query(`PRAGMA foreign_key_list(` + quoteIdent(tbl) + `)`)
			if err != nil {
				return fmt.Errorf("sqlite foreign_key_list(%s): %w", tbl, err)
			}
			type fkPart struct {
				seq      int64
				from, to string
			}
			type fkAcc struct {
				table    string
				onDelete string
				parts    []fkPart
			}
			byID := map[int64]*fkAcc{}
			for frows.Next() {
				var (
					id, seq                       int64
					refTbl, fromCol, toCol        string
					onUpdate, onDelete, matchType string
				)
				if err := frows.Scan(&id, &seq, &refTbl, &fromCol, &toCol, &onUpdate, &onDelete, &matchType); err != nil {
					frows.Close()
					return err
				}
				acc := byID[id]
				if acc == nil {
					acc = &fkAcc{table: strings.ToLower(refTbl), onDelete: normalizeFKAction(onDelete)}
					byID[id] = acc
				}
				acc.parts = append(acc.parts, fkPart{seq: seq, from: strings.ToLower(fromCol), to: strings.ToLower(toCol)})
			}
			if err := frows.Close(); err != nil {
				return err
			}
			if err := frows.Err(); err != nil {
				return err
			}
			for _, acc := range byID {
				slices.SortFunc(acc.parts, func(a, b fkPart) int { return int(a.seq - b.seq) })
				fk := FKSchema{RefTable: acc.table, OnDelete: acc.onDelete}
				for _, p := range acc.parts {
					fk.Columns = append(fk.Columns, p.from)
					fk.RefColumns = append(fk.RefColumns, p.to)
				}
				ts.ForeignKeys = append(ts.ForeignKeys, fk)
			}

			out.Tables[strings.ToLower(tbl)] = ts
		}

		for _, fts := range ftsDefs {
			if fts.contentTable == "" {
				out.Tables[fts.vtab] = TableSchema{
					Columns:  map[string]ColumnSchema{},
					FullText: []FullTextSchema{{Columns: []string{"<missing-content-table:" + fts.vtab + ">"}}},
				}
				continue
			}
			ts, ok := out.Tables[fts.contentTable]
			if !ok {
				out.Tables[fts.vtab] = TableSchema{
					Columns:  map[string]ColumnSchema{},
					FullText: []FullTextSchema{{Columns: []string{"<missing-content-table:" + fts.contentTable + ">"}}},
				}
				continue
			}
			cols := slices.Clone(fts.columns)
			missing := missingSQLiteFTSTriggers(fts.vtab, fts.contentTable, fts.contentRowID, fts.columns, triggersByTable[fts.contentTable])
			for _, m := range missing {
				cols = append(cols, "<missing-trigger:"+m+">")
			}
			slices.Sort(cols)
			ts.FullText = append(ts.FullText, FullTextSchema{Columns: cols})
			out.Tables[fts.contentTable] = ts
		}
		return nil
	})
	return out, err
}

func parseSQLiteFTS5(def string) (cols []string, contentTable, contentRowID string, ok bool) {
	upper := strings.ToUpper(strings.TrimSpace(def))
	if !strings.HasPrefix(upper, "CREATE VIRTUAL TABLE") {
		return nil, "", "", false
	}
	idx := strings.Index(upper, "USING FTS5")
	if idx < 0 {
		return nil, "", "", false
	}
	rest := def[idx+len("USING FTS5"):]
	open := strings.IndexByte(rest, '(')
	closeIdx := strings.LastIndexByte(rest, ')')
	if open < 0 || closeIdx <= open {
		return nil, "", "", false
	}
	contentRowID = "rowid"
	inner := rest[open+1 : closeIdx]
	for _, part := range splitTopLevelComma(inner) {
		p := strings.TrimSpace(part)
		if p == "" {
			continue
		}
		if eq := strings.IndexByte(p, '='); eq >= 0 {
			k := strings.ToLower(strings.TrimSpace(p[:eq]))
			v := strings.TrimSpace(p[eq+1:])
			v = strings.Trim(v, `'"`+"`")
			switch k {
			case "content":
				contentTable = strings.ToLower(v)
			case "content_rowid":
				if v != "" {
					contentRowID = strings.ToLower(v)
				}
			}
			continue
		}
		fields := strings.Fields(p)
		if len(fields) == 0 {
			continue
		}
		unindexed := false
		for _, f := range fields[1:] {
			if strings.EqualFold(f, "UNINDEXED") {
				unindexed = true
				break
			}
		}
		if unindexed {
			continue
		}
		col := strings.ToLower(strings.Trim(fields[0], `'"`+"`[]"))
		if col != "" && !slices.Contains(cols, col) {
			cols = append(cols, col)
		}
	}
	slices.Sort(cols)
	return cols, contentTable, contentRowID, true
}

func splitTopLevelComma(s string) []string {
	var parts []string
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
			continue
		}
		switch ch {
		case '\'', '"':
			quote = ch
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				parts = append(parts, s[start:i])
				start = i + 1
			}
		}
	}
	parts = append(parts, s[start:])
	return parts
}

func missingSQLiteFTSTriggers(vtab, contentTable, contentRowID string, cols, triggers []string) []string {
	var hasInsert, hasDelete, hasUpdate bool
	vtabLower := strings.ToLower(vtab)
	tblLower := strings.ToLower(contentTable)
	rowIDLower := strings.ToLower(contentRowID)
	hasCols := func(body, prefix string) bool {
		for _, c := range cols {
			if !strings.Contains(body, prefix+"."+c) {
				return false
			}
		}
		return true
	}
	hasInsertSync := func(body string) bool {
		return strings.Contains(body, "insert into "+vtabLower) &&
			strings.Contains(body, "rowid") &&
			strings.Contains(body, "new."+rowIDLower) &&
			hasCols(body, "new")
	}
	hasDeleteSync := func(body string) bool {
		return strings.Contains(body, "insert into "+vtabLower) &&
			strings.Contains(body, "'delete'") &&
			strings.Contains(body, "rowid") &&
			strings.Contains(body, "old."+rowIDLower) &&
			hasCols(body, "old")
	}
	hasUpdateGuard := func(head string) bool {
		ofIdx := strings.Index(head, "after update of ")
		onIdx := strings.Index(head, " on "+tblLower)
		whenIdx := strings.Index(head, " when ")
		if ofIdx < 0 || onIdx < ofIdx || whenIdx < onIdx {
			return false
		}
		ofClause := head[ofIdx+len("after update of ") : onIdx]
		whenClause := head[whenIdx+len(" when "):]
		for _, c := range cols {
			if !strings.Contains(ofClause, c) {
				return false
			}
			if !strings.Contains(whenClause, "old."+c) || !strings.Contains(whenClause, "new."+c) {
				return false
			}
		}
		return true
	}
	for _, def := range triggers {
		low := strings.ToLower(strings.Join(strings.Fields(def), " "))
		bi := strings.Index(low, " begin ")
		if bi < 0 {
			continue
		}
		head, body := low[:bi], low[bi:]
		if !strings.Contains(head, " on "+tblLower) {
			continue
		}
		if strings.Contains(head, "after insert") && hasInsertSync(body) {
			hasInsert = true
		}
		if strings.Contains(head, "after delete") && hasDeleteSync(body) {
			hasDelete = true
		}
		if hasUpdateGuard(head) && hasDeleteSync(body) && hasInsertSync(body) {
			hasUpdate = true
		}
	}
	var missing []string
	if !hasInsert {
		missing = append(missing, "insert")
	}
	if !hasDelete {
		missing = append(missing, "delete")
	}
	if !hasUpdate {
		missing = append(missing, "update")
	}
	return missing
}

func quoteIdent(name string) string {
	return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
}

func hasWhereClause(sqlDef string) bool {
	return strings.Contains(strings.ToUpper(sqlDef), " WHERE ")
}

func normalizeSQLiteType(raw string) string {
	u := strings.ToUpper(strings.TrimSpace(raw))
	if i := strings.IndexByte(u, '('); i >= 0 {
		u = strings.TrimSpace(u[:i])
	}
	switch {
	case strings.Contains(u, "INT"):
		return "integer"
	case strings.Contains(u, "CHAR"), strings.Contains(u, "CLOB"), strings.Contains(u, "TEXT"), u == "JSON", u == "JSONB":
		return "text"
	case strings.Contains(u, "BLOB"), u == "BYTEA":
		return "blob"
	case strings.Contains(u, "BOOL"):
		return "boolean"
	case strings.Contains(u, "TIME"), strings.Contains(u, "DATE"):
		return "timestamp"
	case strings.Contains(u, "REAL"), strings.Contains(u, "FLOA"), strings.Contains(u, "DOUB"), strings.Contains(u, "NUM"), strings.Contains(u, "DEC"):
		return "real"
	default:
		return strings.ToLower(u)
	}
}

func normalizeFKAction(act string) string {
	u := strings.ToUpper(strings.TrimSpace(act))
	if u == "" {
		return "NO ACTION"
	}
	return u
}
