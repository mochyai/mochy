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
		{"L0 identity is imported by higher contexts and uses L0 store/query in data",
			graph("activity/sse -> identity", "model/httpapi -> identity/app", "monitor/app -> identity/domain",
				"identity/data -> store/query", "identity/data -> blob"), nil},
		{"L0 identity cannot import higher contexts",
			graph("identity/data -> activity/domain", "identity/data -> files/app"),
			[]string{"rule 1: identity/data -> activity/domain: L0 imports L1",
				"rule 1: identity/data -> files/app: L0 imports L2"}},
		{"L0 identity internal layering and SQL ownership",
			graph("identity -> identity/app", "identity/domain -> identity/app", "identity/app -> identity/data",
				"identity/app -> store/query", "run/app -> identity/data", "run/app -> identity/httpapi", "e2e -> identity/data"),
			[]string{"rule 1: e2e -> identity/data: e2e observes",
				"rule 1: identity -> identity/app: l0 imports its own app",
				"rule 1: identity/app -> identity/data: app imports its own data",
				"rule 1: identity/app -> store/query: only a data layer runs SQL",
				"rule 1: identity/domain -> identity/app: domain imports its own app",
				"rule 1: run/app -> identity/data: only another context's app and domain",
				"rule 1: run/app -> identity/httpapi: only another context's app and domain"}},
		{"cross-unit L0 packages cannot import another L0 unit's app, data or entry",
			graph("kernel -> identity/app", "identity/app -> egress/app", "identity/domain -> egress/app",
				"identity/app -> egress/data", "kernel -> identity/httpapi"),
			[]string{"rule 1: identity/app -> egress/app: L0 imports another L0 unit's app",
				"rule 1: identity/app -> egress/data: L0 imports another L0 unit's data",
				"rule 1: identity/domain -> egress/app: L0 imports another L0 unit's app",
				"rule 1: kernel -> identity/app: L0 imports another L0 unit's app",
				"rule 1: kernel -> identity/httpapi: L0 imports another L0 unit's entry"}},
		{"L0 unit app cannot import another L0 unit's entry",
			graph("egress/app -> identity/httpapi"),
			[]string{"rule 1: egress/app -> identity/httpapi: L0 imports another L0 unit's entry"}},
		{"context cycle through host-free edges",
			graph("files/app -> execution/app", "execution/data -> files/domain"),
			[]string{"context cycle: execution -> files -> execution",
				"rule 1: execution/data -> files/domain", "rule 1: files/app -> execution/app"}},
		{"domain reaches banned eino through a language package",
			graph("run/domain -> runevent", "runevent -> github.com/cloudwego/eino/schema"),
			[]string{"rule 2: run/domain reaches", "rule 2: runevent reaches", "rule 3: runevent imports banned github.com/cloudwego/eino/schema"}},
		{"llm is a pure language package",
			graph("llm -> github.com/x/y"),
			[]string{"rule 2: llm reaches github.com/x/y", "rule 3: llm imports github.com/x/y"}},
		{"banned eino in msg",
			graph("msg -> github.com/cloudwego/eino/schema"),
			[]string{"rule 3: msg imports banned github.com/cloudwego/eino/schema"}},
		{"a standalone package uses the standard library and its own directory",
			graph("run/agui/aguitest -> run/agui", "run/agui -> std:encoding/json"), nil},
		{"a standalone package imports the kernel, sibling, or prefix-colliding package",
			graph("run/agui -> run/domain", "run/agui/aguitest -> kernel", "run/agui -> run/agui2"),
			[]string{"rule 6: run/agui imports run/agui2",
				"rule 6: run/agui imports run/domain",
				"rule 6: run/agui/aguitest imports kernel"}},
		{"banned eino-contrib in toolrt",
			graph("toolrt -> github.com/eino-contrib/jsonschema"),
			[]string{"rule 3: toolrt imports banned github.com/eino-contrib/jsonschema"}},
		{"eino-ext is unnamed third party",
			graph("model/data/protocol -> github.com/cloudwego/eino-ext/components/model/gemini"),
			[]string{"rule 3: model/data/protocol imports github.com/cloudwego/eino-ext/components/model/gemini"}},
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
		{"test kit in production", graph("run/app -> testkit/fakeoai", "run/app -> kernel/logicalclock"),
			[]string{"rule 5: run/app imports test-only kernel/logicalclock",
				"rule 5: run/app imports test-only testkit/fakeoai"}},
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
		{"the server picks the Docker sandbox", graph("cmd/server -> environment/sandbox/docker", "environment/sandbox/docker -> "+dockerSDK+"/client"), nil},
		{"desktop links the Docker sandbox",
			graph("cmd/desktop -> environment/sandbox/docker", "environment/sandbox/docker -> "+dockerSDK+"/client"),
			[]string{"rule 4: cmd/desktop links environment/sandbox/docker", "rule 4: cmd/desktop links " + dockerSDK + "/client"}},
		{"same-unit non-cmd imports of sandbox providers are refused",
			graph("environment/httpapi -> environment/sandbox/docker", "environment/sandbox/docker -> environment/sandbox/e2b"),
			[]string{"rule 4: environment/httpapi imports environment/sandbox/docker; only cmd picks a provider",
				"rule 4: environment/sandbox/docker imports environment/sandbox/e2b; only cmd picks a provider"}},
		{"server and host/wire never link Wails hostui provider",
			graph("cmd/server -> host/hostui/wails", "host/wire -> host/hostui/wails", "host/hostui/wails -> "+wailsSDK+"/pkg/application"),
			[]string{"rule 4: cmd/server links " + wailsSDK + "/pkg/application",
				"rule 4: cmd/server links host/hostui/wails",
				"rule 4: host/wire imports host/hostui/wails; only cmd picks a provider"}},
		{"server never transitively links Wails hostui provider through host/wire",
			graph("cmd/server -> host/wire", "host/wire -> host/hostui/wails", "host/hostui/wails -> "+wailsSDK+"/pkg/application"),
			[]string{"rule 4: cmd/server links " + wailsSDK + "/pkg/application",
				"rule 4: cmd/server links host/hostui/wails",
				"rule 4: host/wire imports host/hostui/wails; only cmd picks a provider"}},
		{"sandbox-helper never links sandbox drivers",
			graph("cmd/sandbox-helper -> environment/sandbox/docker", "environment/sandbox/docker -> "+dockerSDK+"/client"),
			[]string{"rule 4: cmd/sandbox-helper links environment/sandbox/docker",
				"rule 4: cmd/sandbox-helper links " + dockerSDK + "/client"}},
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

// Test files may use their package's drivers, never banned dependencies, an
// assertion library, or a mocking library.
func TestTestImports(t *testing.T) {
	t.Parallel()
	m := graph()
	m.pkg("conversation/domain").test[ext("github.com/cloudwego/eino/schema")] = true
	m.pkg("toolrt").test[ext("github.com/eino-contrib/jsonschema")] = true
	m.pkg("store/pg").test[ext(pgx)] = true
	m.pkg("run/app").test[ext("github.com/stretchr/testify/assert")] = true
	m.pkg(redisBus).test[ext(miniredis)] = true
	m.pkg("e2e").test[ext(miniredis)] = true
	m.pkg("store/pg").test[ext(miniredis)] = true
	got := rule3(m)
	slices.Sort(got)
	want := []string{
		"rule 3: conversation/domain (test) imports banned github.com/cloudwego/eino/schema",
		"rule 3: run/app (test) imports github.com/stretchr/testify/assert",
		"rule 3: store/pg (test) imports " + miniredis,
		"rule 3: toolrt (test) imports banned github.com/eino-contrib/jsonschema",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("rule3 = %q, want %q", got, want)
	}

	// L0 identity test files may not import L1+ layered contexts (such as
	// activity, files, or L1+ test-only packages like host/wiretest).
	im := graph()
	im.pkg("identity/data").test[in("activity/data")] = true
	im.pkg("identity/data").test[in("files/app")] = true
	im.pkg("identity/data").test[in("host/wiretest")] = true
	im.pkg("identity/data").test[in("blob/blobtest")] = true
	im.pkg("identity/data").test[in("store/storetest")] = true
	im.pkg("identity/data").test[in("testkit/contract")] = true
	ig := rule1(im)
	slices.Sort(ig)
	wantIG := []string{
		"rule 1: identity/data (test) -> activity/data: L0 identity tests import L1",
		"rule 1: identity/data (test) -> files/app: L0 identity tests import L2",
		"rule 1: identity/data (test) -> host/wiretest: L0 identity tests import L9",
	}
	if !slices.Equal(ig, wantIG) {
		t.Fatalf("rule1(identity tests) = %q, want %q", ig, wantIG)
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
