package archtest

import (
	"slices"
	"strings"
	"testing"
)

const (
	pgx   = "github.com/jackc/pgx/v5"
	awsS3 = "github.com/aws/aws-sdk-go-v2/service/s3"
)

// Each case is a module of production edges and the violation prefixes the
// rules report on it.
func TestRules(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		m     *module
		wants []string
	}{
		{"higher app calls lower app and domain",
			graph("run/app -> conversation/app", "run/app -> execution/domain", "run/worker -> inbox/app"), nil},
		{"upward edge", graph("conversation/app -> run/app"), []string{"rule 1: conversation/app -> run/app: L3 imports L7"}},
		{"same layer", graph("files/app -> execution/app"), []string{"rule 1: files/app -> execution/app: L2 imports L2"}},
		{"L0 imports a context", graph("kernel -> run/app", "msg/wire -> conversation/domain"),
			[]string{"rule 1: kernel -> run/app: L0 imports L7", "rule 1: msg/wire -> conversation/domain: L0 imports L3"}},
		{"L0 imports L0 and its own unit", graph("msg -> msg/wire", "toolrt -> runevent", "egress -> egress/domain"), nil},
		{"lower data", graph("run/app -> conversation/data"),
			[]string{"rule 1: run/app -> conversation/data: only another context's app and domain"}},
		{"lower entry", graph("run/worker -> tools/worker"),
			[]string{"rule 1: run/worker -> tools/worker: only another context's app and domain"}},
		{"app imports its own data", graph("run/app -> run/data/sqlstore"),
			[]string{"rule 1: run/app -> run/data/sqlstore: app imports its own data"}},
		{"domain imports its own app", graph("run/domain -> run/app"),
			[]string{"rule 1: run/domain -> run/app: domain imports its own app"}},
		{"entry and data use their own context", graph("run/worker -> run/data/sqlstore", "run/data/sqlstore -> run/app"), nil},
		{"composition root imports anything", graph("host/wire -> conversation/data", "cmd/server -> host/wire"), nil},
		{"SQL outside a data layer", graph("run/app -> store/query"),
			[]string{"rule 1: run/app -> store/query: only a data layer runs SQL"}},
		{"binary imported", graph("host/wire -> cmd/server"), []string{"rule 1: host/wire -> cmd/server: binaries"}},
		{"the identity definition package is no part of the identity context",
			graph("activity/sse -> identity", "identity/data -> activity/domain"), nil},
		{"context cycle through host-free edges",
			graph("files/app -> execution/app", "execution/data -> files/domain"),
			[]string{"context cycle: execution -> files -> execution",
				"rule 1: execution/data -> files/domain", "rule 1: files/app -> execution/app"}},
		{"domain reaches eino through a language package",
			graph("run/domain -> runevent", "runevent -> "+eino+"/schema"),
			[]string{"rule 2: run/domain reaches", "rule 2: runevent reaches", "rule 3: runevent imports"}},
		{"eino in a named package", graph("msg -> " + eino + "/schema"), nil},
		{"a standalone package uses the standard library and its own directory",
			graph("agui/aguitest -> agui", "agui -> std:encoding/json"), nil},
		{"a standalone package imports the kernel", graph("agui -> kernel"),
			[]string{"rule 6: agui imports kernel"}},
		{"eino elsewhere", graph("run/app -> " + eino + "/schema"), []string{"rule 3: run/app imports"}},
		{"eino-ext is no eino", graph("model/data/protocol -> " + eino + "-ext/components/model/gemini"),
			[]string{"rule 3: model/data/protocol imports " + eino + "-ext/components/model/gemini"}},
		{"unnamed third party", graph("run/app -> github.com/x/y"), []string{"rule 3: run/app imports github.com/x/y"}},
		{"provider picked outside cmd", graph("host/wire -> store/pg"), []string{"rule 4: host/wire imports store/pg"}},
		{"localfs provider picked outside cmd", graph("host/wire -> blob/localfs"), []string{"rule 4: host/wire imports blob/localfs"}},
		{"server and desktop may link localfs", graph("cmd/server -> blob/localfs", "cmd/desktop -> blob/localfs"), nil},
		{"desktop links pg",
			graph("cmd/desktop -> store/pg", "store/pg -> "+pgx),
			[]string{"rule 4: cmd/desktop links " + pgx, "rule 4: cmd/desktop links store/pg"}},
		{"server may link pg", graph("cmd/server -> store/pg", "store/pg -> "+pgx), nil},
		{"desktop links s3",
			graph("cmd/desktop -> blob/s3", "blob/s3 -> "+awsS3),
			[]string{"rule 4: cmd/desktop links blob/s3", "rule 4: cmd/desktop links " + awsS3}},
		{"server may link s3", graph("cmd/server -> blob/s3", "blob/s3 -> "+awsS3), nil},
		{"test kit in production", graph("run/app -> testkit/fakeoai"), []string{"rule 5: run/app imports test-only testkit/fakeoai"}},
		{"test kit uses test kit", graph("store/storetest/matrix -> store/storetest"), nil},
		{"directory without a layer", graph("billing/app -> run/data/sql", "conversation/app -> billing/app"),
			[]string{"layers: billing has no layer"}},
		{"unlayered test directories", graph("e2e -> testkit/fakeoai", "archtest -> kernel"), nil},
		{"e2e runs SQL", graph("e2e -> store/query"), []string{"rule 1: e2e -> store/query: e2e observes"}},
		{"providers, composition root and test kits reach the hint bus",
			graph("store/app -> store/hintbus", "store/pg -> store/hintbus", "store/sqlite -> store/hintbus",
				"host/wire -> store/hintbus", "cmd/server -> store/hintbus", "store/storetest/bustest -> store/hintbus"), nil},
		{"context code reaches the hint bus", graph("run/app -> store/hintbus", "execution/data -> store/hintbus"),
			[]string{"rule 1: execution/data -> store/hintbus: only store providers", "rule 1: run/app -> store/hintbus: only store providers"}},
		{"the server picks the Redis bus", graph("cmd/server -> "+redisBus, redisBus+" -> "+goRedis, redisBus+" -> store/hintbus"), nil},
		{"host picks the Redis bus", graph("host/wire -> "+redisBus, redisBus+" -> "+goRedis),
			[]string{"rule 4: host/wire imports " + redisBus + "; only cmd picks a provider"}},
		{"desktop links the Redis bus",
			graph("cmd/desktop -> "+redisBus, redisBus+" -> "+goRedis),
			[]string{"rule 4: cmd/desktop links " + goRedis, "rule 4: cmd/desktop links " + redisBus}},
		{"desktop links go-redis through a provider",
			graph("cmd/desktop -> store/sqlite", "store/sqlite -> "+goRedis),
			[]string{"rule 3: store/sqlite imports " + goRedis, "rule 4: cmd/desktop links " + goRedis}},
		{"the oidc provider uses the JOSE library", graph("cmd/server -> identity/oidc", "identity/oidc -> "+goJose,
			"identity/oidc -> golang.org/x/oauth2"), nil},
		{"desktop links the JOSE library",
			graph("cmd/desktop -> host/wire", "host/wire -> identity/httpmw", "identity/httpmw -> "+goJose),
			[]string{"rule 3: identity/httpmw imports " + goJose, "rule 4: cmd/desktop links " + goJose}},
		{"the server picks the Docker sandbox", graph("cmd/server -> execenv/docker", "execenv/docker -> "+dockerSDK+"/client"), nil},
		{"desktop links the Docker sandbox",
			graph("cmd/desktop -> execenv/docker", "execenv/docker -> "+dockerSDK+"/client"),
			[]string{"rule 4: cmd/desktop links execenv/docker", "rule 4: cmd/desktop links " + dockerSDK + "/client"}},
		{"the Docker client elsewhere", graph("environment/app -> " + dockerSDK + "/client"),
			[]string{"rule 3: environment/app imports " + dockerSDK + "/client"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := check(tt.m)
			if len(got) != len(tt.wants) {
				t.Fatalf("got %q, want %d violations %q", got, len(tt.wants), tt.wants)
			}
			slices.Sort(got)
			for i, w := range tt.wants {
				if !strings.HasPrefix(got[i], w) {
					t.Errorf("violation %d = %q, want prefix %q", i, got[i], w)
				}
			}
		})
	}
}

// Test files may use eino and their package's drivers, never an assertion
// or mocking library.
func TestTestImports(t *testing.T) {
	t.Parallel()
	m := graph()
	m.pkg("conversation/domain").test[ext(eino+"/schema")] = true
	m.pkg("store/pg").test[ext(pgx)] = true
	m.pkg("run/app").test[ext("github.com/stretchr/testify/assert")] = true
	m.pkg(redisBus).test[ext(miniredis)] = true
	m.pkg("e2e").test[ext(miniredis)] = true
	m.pkg("store/pg").test[ext(miniredis)] = true
	got := rule3(m)
	slices.Sort(got)
	if len(got) != 2 || !strings.HasPrefix(got[0], "rule 3: run/app (test) imports github.com/stretchr/testify") ||
		!strings.HasPrefix(got[1], "rule 3: store/pg (test) imports "+miniredis) {
		t.Fatalf("rule3 = %q, want the assertion library and miniredis outside the bus's tests refused", got)
	}
}

// TestE2EQueryRule verifies the bidirectional ratchet on internal/e2e files
// importing direct DB/data packages (store/query, store/pg, store/sqlite,
// */data): listed files pass, unlisted files fail, test-only packages pass,
// and stale entries fail once their imports are removed.
func TestE2EQueryRule(t *testing.T) {
	t.Parallel()
	allow := map[string]string{
		"allowed_test.go": "named exception",
		"stale_test.go":   "cleaned up",
	}
	m := graph()
	e2e := m.pkg("e2e")
	e2e.testFiles["allowed_test.go"] = map[imp]bool{in("store/query"): true, in("store/pg"): true, in("work/data"): true}
	e2e.testFiles["new_query_test.go"] = map[imp]bool{in("store/query"): true}
	e2e.testFiles["new_pg_test.go"] = map[imp]bool{in("store/pg"): true}
	e2e.testFiles["new_sqlite_test.go"] = map[imp]bool{in("store/sqlite"): true}
	e2e.testFiles["new_data_test.go"] = map[imp]bool{in("work/data"): true}
	e2e.testFiles["clean_test.go"] = map[imp]bool{
		in("testkit/fakeoai"):                true,
		in("store/storetest/matrix"):         true,
		in("model/data/protocol/prefixtest"): true,
	}

	got := ruleE2EQuery(m, allow)
	want := []string{
		"rule e2e-query: allowlist entry stale_test.go no longer imports store/query, store/pg, store/sqlite, or */data; remove it",
		"rule e2e-query: e2e/new_data_test.go imports work/data; e2e observes the server through public interfaces",
		"rule e2e-query: e2e/new_pg_test.go imports store/pg; e2e observes the server through public interfaces",
		"rule e2e-query: e2e/new_query_test.go imports store/query; e2e observes the server through public interfaces",
		"rule e2e-query: e2e/new_sqlite_test.go imports store/sqlite; e2e observes the server through public interfaces",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("ruleE2EQuery = %q, want %q", got, want)
	}

	for _, f := range []string{"new_query_test.go", "new_pg_test.go", "new_sqlite_test.go", "new_data_test.go"} {
		delete(e2e.testFiles, f)
	}
	delete(allow, "stale_test.go")
	if got := ruleE2EQuery(m, allow); len(got) != 0 {
		t.Fatalf("clean allowlist violations = %q, want none", got)
	}

	// Non-test production files under e2e must also be blocked from importing
	// direct DB/data packages by rule 1.
	e2e.prod[in("store/pg")] = true
	e2e.prod[in("work/data")] = true
	gotRule1 := rule1(m)
	slices.Sort(gotRule1)
	wantRule1 := []string{
		"rule 1: e2e -> store/pg: e2e observes the server through public interfaces, not direct database or data-layer imports",
		"rule 1: e2e -> work/data: e2e observes the server through public interfaces, not direct database or data-layer imports",
	}
	if !slices.Equal(gotRule1, wantRule1) {
		t.Fatalf("rule1(e2e) = %q, want %q", gotRule1, wantRule1)
	}
}
