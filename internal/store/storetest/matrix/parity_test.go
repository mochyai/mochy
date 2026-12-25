package matrix_test

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/mochyai/mochy/internal/store"
	"github.com/mochyai/mochy/internal/store/pg"
	"github.com/mochyai/mochy/internal/store/sqlite"
	"github.com/mochyai/mochy/internal/store/storetest"
	"github.com/mochyai/mochy/internal/store/storetest/matrix"
)

func migPair(pgSQL, sqSQL string) []store.Migrations {
	return []store.Migrations{{
		Component: "parity_probe",
		PG:        fstest.MapFS{"0001_init.sql": &fstest.MapFile{Data: []byte(pgSQL)}},
		SQLite:    fstest.MapFS{"0001_init.sql": &fstest.MapFile{Data: []byte(sqSQL)}},
	}}
}

func TestCheckMigrationParityRealAppliedSchema(t *testing.T) {
	t.Parallel()
	matrix.AdminDSN(t) // requires PG; skips if unset unless MOCHY_REQUIRE_PG=1

	goodPG := `
CREATE TABLE parity_parents (
	id TEXT PRIMARY KEY,
	owner TEXT NOT NULL,
	active BOOLEAN NOT NULL DEFAULT TRUE,
	created_at TIMESTAMPTZ NOT NULL,
	meta JSONB NOT NULL DEFAULT '{}'::jsonb
);
CREATE INDEX parity_parents_owner_idx ON parity_parents (owner) WHERE active;
CREATE TABLE parity_children (
	id TEXT PRIMARY KEY,
	parent_id TEXT NOT NULL REFERENCES parity_parents(id) ON DELETE CASCADE,
	seq BIGINT NOT NULL,
	payload BYTEA
);
CREATE UNIQUE INDEX parity_children_parent_seq_uidx ON parity_children (parent_id, seq);
CREATE SEQUENCE parity_counter_seq;
`
	goodSQ := `
CREATE TABLE parity_parents (
	id TEXT PRIMARY KEY,
	owner TEXT NOT NULL,
	active INTEGER NOT NULL DEFAULT 1,
	created_at TEXT NOT NULL,
	meta TEXT NOT NULL DEFAULT '{}'
);
CREATE INDEX parity_parents_owner_idx ON parity_parents (owner) WHERE active = 1;
CREATE TABLE parity_children (
	id TEXT PRIMARY KEY,
	parent_id TEXT NOT NULL REFERENCES parity_parents(id) ON DELETE CASCADE,
	seq INTEGER NOT NULL,
	payload BLOB
);
CREATE UNIQUE INDEX parity_children_parent_seq_uidx ON parity_children (parent_id, seq);
CREATE TABLE parity_counter_seq (id INTEGER PRIMARY KEY, last INTEGER NOT NULL);
`
	// Matching dual-engine schema must pass CheckMigrationParity with zero errors.
	storetest.CheckMigrationParity(t, migPair(goodPG, goodSQ))

	cases := []struct {
		name  string
		pgSQL string
		sqSQL string
		want  string
	}{
		{
			name:  "missing column",
			pgSQL: `CREATE TABLE t_col (id TEXT PRIMARY KEY, extra TEXT NOT NULL);`,
			sqSQL: `CREATE TABLE t_col (id TEXT PRIMARY KEY);`,
			want:  "t_col.extra: present in pg, missing in sqlite",
		},
		{
			name:  "incompatible type",
			pgSQL: `CREATE TABLE t_typ (id TEXT PRIMARY KEY, n BIGINT NOT NULL);`,
			sqSQL: `CREATE TABLE t_typ (id TEXT PRIMARY KEY, n TEXT NOT NULL);`,
			want:  "incompatible types",
		},
		{
			name:  "not_null mismatch",
			pgSQL: `CREATE TABLE t_nn (id TEXT PRIMARY KEY, v TEXT NOT NULL);`,
			sqSQL: `CREATE TABLE t_nn (id TEXT PRIMARY KEY, v TEXT);`,
			want:  "not_null mismatch",
		},
		{
			name:  "missing index",
			pgSQL: `CREATE TABLE t_idx (id TEXT PRIMARY KEY, k TEXT NOT NULL); CREATE INDEX t_idx_k ON t_idx (k);`,
			sqSQL: `CREATE TABLE t_idx (id TEXT PRIMARY KEY, k TEXT NOT NULL);`,
			want:  "index mismatch",
		},
		{
			name:  "unique vs non-unique index",
			pgSQL: `CREATE TABLE t_uidx (id TEXT PRIMARY KEY, k TEXT NOT NULL); CREATE UNIQUE INDEX t_uidx_k ON t_uidx (k);`,
			sqSQL: `CREATE TABLE t_uidx (id TEXT PRIMARY KEY, k TEXT NOT NULL); CREATE INDEX t_uidx_k ON t_uidx (k);`,
			want:  "index mismatch",
		},
		{
			name: "foreign key on_delete mismatch",
			pgSQL: `CREATE TABLE t_p (id TEXT PRIMARY KEY);
				CREATE TABLE t_c (id TEXT PRIMARY KEY, pid TEXT NOT NULL REFERENCES t_p(id) ON DELETE CASCADE);`,
			sqSQL: `CREATE TABLE t_p (id TEXT PRIMARY KEY);
				CREATE TABLE t_c (id TEXT PRIMARY KEY, pid TEXT NOT NULL REFERENCES t_p(id));`,
			want: "foreign key mismatch",
		},
	}

	skipBase := func(t *testing.T) map[string]bool {
		t.Helper()
		db, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), nil)
		if err != nil {
			t.Fatal(err)
		}
		defer db.Close()
		s, err := storetest.IntrospectSchema(t.Context(), db, nil)
		if err != nil {
			t.Fatal(err)
		}
		m := make(map[string]bool, len(s.Tables))
		for k := range s.Tables {
			m[k] = true
		}
		return m
	}(t)

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			migs := migPair(tc.pgSQL, tc.sqSQL)
			sqDB, err := sqlite.Open(t.Context(), "sqlite:"+t.TempDir(), migs)
			if err != nil {
				t.Fatal(err)
			}
			defer sqDB.Close()
			pgDB, err := pg.Open(t.Context(), matrix.PGDatabase(t), migs)
			if err != nil {
				t.Fatal(err)
			}
			defer pgDB.Close()

			sqSchema, err := storetest.IntrospectSchema(t.Context(), sqDB, skipBase)
			if err != nil {
				t.Fatal(err)
			}
			pgSchema, err := storetest.IntrospectSchema(t.Context(), pgDB, skipBase)
			if err != nil {
				t.Fatal(err)
			}
			diffs := storetest.CompareAppliedSchemas(pgSchema, sqSchema)
			joined := strings.Join(diffs, "; ")
			if !strings.Contains(joined, tc.want) {
				t.Fatalf("diffs = %q, want substring %q", joined, tc.want)
			}
		})
	}
}
