package storetest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/mochyai/mochy/internal/store"
)

// AppliedSchema holds the normalized tables, sequences, columns, primary keys,
// indexes, and foreign keys introspected from a migrated database.
type AppliedSchema struct {
	Tables    map[string]TableSchema
	Sequences map[string]bool
}

// TableSchema describes one table's applied structure.
type TableSchema struct {
	Columns     map[string]ColumnSchema
	PrimaryKey  []string
	Indexes     []IndexSchema
	ForeignKeys []FKSchema
	FullText    []FullTextSchema
}

// FullTextSchema describes one full-text search index bound to a table's
// columns (a SQLite external-content FTS5 virtual table with sync triggers,
// or a PostgreSQL GIN to_tsvector expression index).
type FullTextSchema struct {
	Columns []string
}

// ColumnSchema describes one column's normalized type and nullability.
type ColumnSchema struct {
	Type    string
	NotNull bool
}

// IndexSchema describes a non-primary-key index (explicit or unique constraint).
type IndexSchema struct {
	Name    string
	Unique  bool
	Columns []string
	Partial bool
}

// FKSchema describes one foreign key constraint.
type FKSchema struct {
	Columns    []string
	RefTable   string
	RefColumns []string
	OnDelete   string
}

// IntrospectSchema reads the applied tables, columns, primary keys, indexes,
// and foreign keys of db, skipping any table name present in skipTables.
func IntrospectSchema(ctx context.Context, db store.DB, skipTables map[string]bool) (AppliedSchema, error) {
	switch db.Engine() {
	case store.EngineSQLite:
		return introspectSQLite(ctx, db, skipTables)
	case store.EnginePG:
		return introspectPG(ctx, db, skipTables)
	default:
		return AppliedSchema{}, fmt.Errorf("storetest: unsupported engine %q", db.Engine())
	}
}

// CompareAppliedSchemas returns human-readable schema drift messages between
// a PostgreSQL AppliedSchema and a SQLite AppliedSchema.
func CompareAppliedSchemas(pg, sq AppliedSchema) []string {
	var diffs []string
	matchedSeq := map[string]bool{}
	allTables := unionKeys(pg.Tables, sq.Tables)
	for _, tbl := range allTables {
		pt, hasPG := pg.Tables[tbl]
		st, hasSQ := sq.Tables[tbl]
		if !hasPG {
			if pg.Sequences[tbl] {
				matchedSeq[tbl] = true
				continue
			}
			diffs = append(diffs, fmt.Sprintf("table %s: present in sqlite, missing in pg", tbl))
			continue
		}
		if !hasSQ {
			diffs = append(diffs, fmt.Sprintf("table %s: present in pg, missing in sqlite", tbl))
			continue
		}

		// Columns
		for _, col := range unionKeys(pt.Columns, st.Columns) {
			pc, hasP := pt.Columns[col]
			sc, hasS := st.Columns[col]
			if !hasP {
				diffs = append(diffs, fmt.Sprintf("table %s.%s: present in sqlite, missing in pg", tbl, col))
				continue
			}
			if !hasS {
				diffs = append(diffs, fmt.Sprintf("table %s.%s: present in pg, missing in sqlite", tbl, col))
				continue
			}
			if !typesCompatible(pc.Type, sc.Type) {
				diffs = append(diffs, fmt.Sprintf("table %s.%s: incompatible types pg=%s sqlite=%s", tbl, col, pc.Type, sc.Type))
			}
			if pc.NotNull != sc.NotNull {
				diffs = append(diffs, fmt.Sprintf("table %s.%s: not_null mismatch pg=%v sqlite=%v", tbl, col, pc.NotNull, sc.NotNull))
			}
		}

		// Primary key
		if !slices.Equal(pt.PrimaryKey, st.PrimaryKey) {
			diffs = append(diffs, fmt.Sprintf("table %s: primary key mismatch pg=%v sqlite=%v", tbl, pt.PrimaryKey, st.PrimaryKey))
		}

		// Indexes (compare structural signatures so auto-generated unique names match)
		pgIdx := indexSignatureCounts(pt.Indexes)
		sqIdx := indexSignatureCounts(st.Indexes)
		for _, sig := range unionKeys(pgIdx, sqIdx) {
			if pgIdx[sig] != sqIdx[sig] {
				diffs = append(diffs, fmt.Sprintf("table %s: index mismatch %s (pg=%d sqlite=%d)", tbl, sig, pgIdx[sig], sqIdx[sig]))
			}
		}

		// Foreign keys
		pgFK := fkSignatureCounts(pt.ForeignKeys)
		sqFK := fkSignatureCounts(st.ForeignKeys)
		for _, sig := range unionKeys(pgFK, sqFK) {
			if pgFK[sig] != sqFK[sig] {
				diffs = append(diffs, fmt.Sprintf("table %s: foreign key mismatch %s (pg=%d sqlite=%d)", tbl, sig, pgFK[sig], sqFK[sig]))
			}
		}

		// Full-text indexes (structural column parity across FTS5 and PG GIN tsvector)
		pgFT := fullTextSignatureCounts(pt.FullText)
		sqFT := fullTextSignatureCounts(st.FullText)
		for _, sig := range unionKeys(pgFT, sqFT) {
			if pgFT[sig] != sqFT[sig] {
				diffs = append(diffs, fmt.Sprintf("table %s: full-text index mismatch %s (pg=%d sqlite=%d)", tbl, sig, pgFT[sig], sqFT[sig]))
			}
		}
	}
	for _, seq := range slices.Sorted(maps.Keys(pg.Sequences)) {
		if !matchedSeq[seq] {
			diffs = append(diffs, fmt.Sprintf("sequence %s: present in pg, missing counter table in sqlite", seq))
		}
	}
	return diffs
}

func indexSignatureCounts(idxs []IndexSchema) map[string]int {
	m := map[string]int{}
	for _, idx := range idxs {
		sig := fmt.Sprintf("unique=%v partial=%v cols=(%s)", idx.Unique, idx.Partial, strings.Join(idx.Columns, ","))
		m[sig]++
	}
	return m
}

func fkSignatureCounts(fks []FKSchema) map[string]int {
	m := map[string]int{}
	for _, fk := range fks {
		sig := fmt.Sprintf("(%s)->%s(%s) on_delete=%s",
			strings.Join(fk.Columns, ","), fk.RefTable, strings.Join(fk.RefColumns, ","), fk.OnDelete)
		m[sig]++
	}
	return m
}

func fullTextSignatureCounts(fts []FullTextSchema) map[string]int {
	m := map[string]int{}
	for _, ft := range fts {
		cols := slices.Clone(ft.Columns)
		slices.Sort(cols)
		sig := fmt.Sprintf("cols=(%s)", strings.Join(cols, ","))
		m[sig]++
	}
	return m
}

func unionKeys[V any](a, b map[string]V) []string {
	seen := make(map[string]bool, len(a)+len(b))
	for k := range a {
		seen[k] = true
	}
	for k := range b {
		seen[k] = true
	}
	return slices.Sorted(maps.Keys(seen))
}

// typesCompatible reports whether a normalized PG column type and SQLite column
// type represent the same logical value domain in Mochy's dual-engine schema.
func typesCompatible(pgType, sqType string) bool {
	if pgType == sqType {
		return true
	}
	switch pgType {
	case "boolean":
		return sqType == "integer"
	case "timestamp":
		// SQLite stores timestamps as TEXT (RFC3339), INTEGER (epoch), or TIMESTAMP affinity.
		return sqType == "text" || sqType == "integer"
	case "json":
		return sqType == "text"
	case "real":
		return sqType == "integer"
	}
	return false
}
