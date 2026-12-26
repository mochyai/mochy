package storetest

import (
	"context"
	"fmt"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/query"
)

func introspectPG(ctx context.Context, db store.DB, skipTables map[string]bool) (AppliedSchema, error) {
	out := AppliedSchema{Tables: map[string]TableSchema{}, Sequences: map[string]bool{}}
	err := db.Read(ctx, func(_ context.Context, s store.Snapshot) error {
		q := query.Of(s)
		// Standalone sequences (not owned by a table column) correspond to
		// single-row counter tables in SQLite.
		srows, err := q.Query(`SELECT c.relname
			FROM pg_class c
			JOIN pg_namespace ns ON ns.oid = c.relnamespace
			WHERE ns.nspname = 'public' AND c.relkind = 'S'
			AND NOT EXISTS (SELECT 1 FROM pg_depend d WHERE d.objid = c.oid AND d.deptype IN ('a', 'i'))`)
		if err != nil {
			return fmt.Errorf("pg sequences: %w", err)
		}
		for srows.Next() {
			var name string
			if err := srows.Scan(&name); err != nil {
				srows.Close()
				return err
			}
			if !skipTables[name] {
				out.Sequences[strings.ToLower(name)] = true
			}
		}
		if err := srows.Close(); err != nil {
			return err
		}
		if err := srows.Err(); err != nil {
			return err
		}

		rows, err := q.Query(`SELECT table_name FROM information_schema.tables WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY table_name`)
		if err != nil {
			return fmt.Errorf("pg tables: %w", err)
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

		for _, tbl := range tables {
			ts := TableSchema{Columns: map[string]ColumnSchema{}}

			crows, err := q.Query(`SELECT column_name, data_type, udt_name, is_nullable
				FROM information_schema.columns
				WHERE table_schema = 'public' AND table_name = ?
				ORDER BY ordinal_position`, tbl)
			if err != nil {
				return fmt.Errorf("pg columns(%s): %w", tbl, err)
			}
			for crows.Next() {
				var name, dataType, udtName, nullable string
				if err := crows.Scan(&name, &dataType, &udtName, &nullable); err != nil {
					crows.Close()
					return err
				}
				ts.Columns[strings.ToLower(name)] = ColumnSchema{
					Type:    normalizePGType(dataType, udtName),
					NotNull: strings.EqualFold(nullable, "NO"),
				}
			}
			if err := crows.Close(); err != nil {
				return err
			}
			if err := crows.Err(); err != nil {
				return err
			}

			irows, err := q.Query(`SELECT
					ic.relname,
					i.indisprimary,
					i.indisunique,
					i.indpred IS NOT NULL,
					am.amname,
					pg_get_indexdef(i.indexrelid),
					COALESCE(a.attname, '<expr>')
				FROM pg_index i
				JOIN pg_class tc ON tc.oid = i.indrelid
				JOIN pg_namespace ns ON ns.oid = tc.relnamespace
				JOIN pg_class ic ON ic.oid = i.indexrelid
				JOIN pg_am am ON am.oid = ic.relam
				CROSS JOIN LATERAL unnest(i.indkey::int2[]) WITH ORDINALITY AS k(attnum, ord)
				LEFT JOIN pg_attribute a ON a.attrelid = tc.oid AND a.attnum = k.attnum
				WHERE ns.nspname = 'public' AND tc.relname = ? AND k.ord <= i.indnkeyatts
				ORDER BY ic.relname, k.ord`, tbl)
			if err != nil {
				return fmt.Errorf("pg indexes(%s): %w", tbl, err)
			}
			type idxAcc struct {
				name      string
				isPrimary bool
				unique    bool
				partial   bool
				amname    string
				indexDef  string
				cols      []string
			}
			idxMap := map[string]*idxAcc{}
			var idxOrder []string
			for irows.Next() {
				var (
					name              string
					isPrimary, unique bool
					partial           bool
					amname, indexDef  string
					colName           string
				)
				if err := irows.Scan(&name, &isPrimary, &unique, &partial, &amname, &indexDef, &colName); err != nil {
					irows.Close()
					return err
				}
				acc := idxMap[name]
				if acc == nil {
					acc = &idxAcc{
						name:      strings.ToLower(name),
						isPrimary: isPrimary,
						unique:    unique,
						partial:   partial,
						amname:    strings.ToLower(amname),
						indexDef:  indexDef,
					}
					idxMap[name] = acc
					idxOrder = append(idxOrder, name)
				}
				acc.cols = append(acc.cols, strings.ToLower(colName))
			}
			if err := irows.Close(); err != nil {
				return err
			}
			if err := irows.Err(); err != nil {
				return err
			}
			for _, name := range idxOrder {
				acc := idxMap[name]
				if acc.isPrimary {
					ts.PrimaryKey = acc.cols
					for _, col := range acc.cols {
						if c, ok := ts.Columns[col]; ok {
							c.NotNull = true
							ts.Columns[col] = c
						}
					}
					continue
				}
				if acc.amname == "gin" {
					if ftCols, ok := extractPGTsvectorColumns(acc.indexDef, ts.Columns); ok {
						ts.FullText = append(ts.FullText, FullTextSchema{Columns: ftCols})
						continue
					}
				}
				ts.Indexes = append(ts.Indexes, IndexSchema{
					Name:    acc.name,
					Unique:  acc.unique,
					Columns: acc.cols,
					Partial: acc.partial,
				})
			}

			frows, err := q.Query(`SELECT
					c.conname,
					rc.relname,
					c.confdeltype::text,
					la.attname,
					ra.attname
				FROM pg_constraint c
				JOIN pg_class tc ON tc.oid = c.conrelid
				JOIN pg_namespace ns ON ns.oid = tc.relnamespace
				JOIN pg_class rc ON rc.oid = c.confrelid
				CROSS JOIN LATERAL unnest(c.conkey, c.confkey) WITH ORDINALITY AS k(lnum, rnum, ord)
				JOIN pg_attribute la ON la.attrelid = c.conrelid AND la.attnum = k.lnum
				JOIN pg_attribute ra ON ra.attrelid = c.confrelid AND ra.attnum = k.rnum
				WHERE ns.nspname = 'public' AND tc.relname = ? AND c.contype = 'f'
				ORDER BY c.conname, k.ord`, tbl)
			if err != nil {
				return fmt.Errorf("pg fks(%s): %w", tbl, err)
			}
			fkMap := map[string]*FKSchema{}
			var fkOrder []string
			for frows.Next() {
				var conName, refTbl, delCode, lcol, rcol string
				if err := frows.Scan(&conName, &refTbl, &delCode, &lcol, &rcol); err != nil {
					frows.Close()
					return err
				}
				fk := fkMap[conName]
				if fk == nil {
					fk = &FKSchema{RefTable: strings.ToLower(refTbl), OnDelete: pgDelAction(delCode)}
					fkMap[conName] = fk
					fkOrder = append(fkOrder, conName)
				}
				fk.Columns = append(fk.Columns, strings.ToLower(lcol))
				fk.RefColumns = append(fk.RefColumns, strings.ToLower(rcol))
			}
			if err := frows.Close(); err != nil {
				return err
			}
			if err := frows.Err(); err != nil {
				return err
			}
			for _, name := range fkOrder {
				ts.ForeignKeys = append(ts.ForeignKeys, *fkMap[name])
			}

			out.Tables[strings.ToLower(tbl)] = ts
		}
		return nil
	})
	return out, err
}

func normalizePGType(dataType, udtName string) string {
	d := strings.ToLower(strings.TrimSpace(dataType))
	u := strings.ToLower(strings.TrimSpace(udtName))
	switch {
	case d == "bigint" || d == "integer" || d == "smallint" || u == "int8" || u == "int4" || u == "int2":
		return "integer"
	case d == "text" || d == "character varying" || d == "character" || u == "varchar" || u == "bpchar":
		return "text"
	case d == "boolean" || u == "bool":
		return "boolean"
	case d == "bytea" || u == "bytea":
		return "blob"
	case d == "jsonb" || d == "json":
		return "json"
	case strings.HasPrefix(d, "timestamp") || d == "date" || u == "timestamptz" || u == "timestamp":
		return "timestamp"
	case d == "double precision" || d == "real" || d == "numeric":
		return "real"
	default:
		return d
	}
}

func pgDelAction(code string) string {
	switch code {
	case "a":
		return "NO ACTION"
	case "r":
		return "RESTRICT"
	case "c":
		return "CASCADE"
	case "n":
		return "SET NULL"
	case "d":
		return "SET DEFAULT"
	default:
		return code
	}
}

// extractPGTsvectorColumns parses a PostgreSQL GIN index definition containing
// one or more to_tsvector(...) calls and returns the sorted unique base-table
// columns referenced inside their text expressions.
func extractPGTsvectorColumns(indexDef string, tableCols map[string]ColumnSchema) ([]string, bool) {
	low := strings.ToLower(indexDef)
	const needle = "to_tsvector("
	pos := 0
	found := false
	var cols []string
	for {
		idx := strings.Index(low[pos:], needle)
		if idx < 0 {
			break
		}
		found = true
		argStart := pos + idx + len(needle)
		depth := 1
		var quote byte
		argEnd := -1
		for i := argStart; i < len(indexDef); i++ {
			ch := indexDef[i]
			if quote != 0 {
				if ch == quote {
					if i+1 < len(indexDef) && indexDef[i+1] == quote {
						i++
						continue
					}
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
				depth--
				if depth == 0 {
					argEnd = i
				}
			}
			if argEnd >= 0 {
				break
			}
		}
		if argEnd < 0 {
			break
		}
		args := splitTopLevelComma(indexDef[argStart:argEnd])
		if len(args) > 0 {
			textExpr := args[len(args)-1]
			for _, id := range extractExprIdentifiers(textExpr) {
				if _, exists := tableCols[id]; exists && !slices.Contains(cols, id) {
					cols = append(cols, id)
				}
			}
		}
		pos = argEnd + 1
	}
	if !found {
		return nil, false
	}
	slices.Sort(cols)
	return cols, true
}

// extractExprIdentifiers scans a PostgreSQL expression and returns lowercased
// identifiers that are not string literals, type casts (::type), or function
// names (ident(...)).
func extractExprIdentifiers(expr string) []string {
	var out []string
	i := 0
	for i < len(expr) {
		ch := expr[i]
		// Skip single-quoted SQL string literals.
		if ch == '\'' {
			i++
			for i < len(expr) {
				if expr[i] == '\'' {
					if i+1 < len(expr) && expr[i+1] == '\'' {
						i += 2
						continue
					}
					i++
					break
				}
				i++
			}
			continue
		}
		// Skip ::type casts (both ::ident and ::"quoted ident").
		if ch == ':' && i+1 < len(expr) && expr[i+1] == ':' {
			i += 2
			for i < len(expr) && (expr[i] == ' ' || expr[i] == '\t') {
				i++
			}
			if i < len(expr) && expr[i] == '"' {
				i++
				for i < len(expr) {
					if expr[i] == '"' {
						i++
						break
					}
					i++
				}
			} else {
				for i < len(expr) && isPGIdentChar(expr[i]) {
					i++
				}
			}
			continue
		}
		// Double-quoted identifier.
		if ch == '"' {
			start := i + 1
			i++
			for i < len(expr) {
				if expr[i] == '"' {
					if i+1 < len(expr) && expr[i+1] == '"' {
						i += 2
						continue
					}
					break
				}
				i++
			}
			ident := strings.ReplaceAll(expr[start:i], `""`, `"`)
			if i < len(expr) {
				i++
			}
			if !nextNonSpaceIs(expr, i, '(') {
				out = append(out, strings.ToLower(ident))
			}
			continue
		}
		// Bare identifier.
		if isPGIdentStart(ch) {
			start := i
			i++
			for i < len(expr) && isPGIdentChar(expr[i]) {
				i++
			}
			ident := expr[start:i]
			if !nextNonSpaceIs(expr, i, '(') {
				out = append(out, strings.ToLower(ident))
			}
			continue
		}
		i++
	}
	return out
}

func isPGIdentStart(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || b == '_'
}

func isPGIdentChar(b byte) bool {
	return isPGIdentStart(b) || (b >= '0' && b <= '9')
}

func nextNonSpaceIs(s string, i int, want byte) bool {
	for i < len(s) && (s[i] == ' ' || s[i] == '\t' || s[i] == '\n' || s[i] == '\r') {
		i++
	}
	return i < len(s) && s[i] == want
}
