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
		rows, err := q.Query(`SELECT name FROM sqlite_master WHERE type = 'table' AND name NOT LIKE 'sqlite_%' ORDER BY name`)
		if err != nil {
			return fmt.Errorf("sqlite tables: %w", err)
		}
		var tables []string
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return err
			}
			if !skipTables[name] {
				tables = append(tables, name)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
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
		return nil
	})
	return out, err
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
