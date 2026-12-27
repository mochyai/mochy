package archtest

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/mochyai/mochy/internal/testkit/layers"
)

// The five rules of arch-round2 3.2, the standalone rule and the host/wire
// rule. Each returns one line per violation.

// formProviders are the providers chosen per deployment form: only cmd
// picks them (rule 4).
var formProviders = []string{
	"store/pg", "store/sqlite", redisBus, "blob/localfs", "blob/s3",
	"identity/local", "identity/builtin", "identity/oidc",
	"environment/sandbox/docker", "environment/sandbox/e2b",
	"host/hostui/wails",
}

// desktopBanned are the server-only providers cmd/desktop never links, and
// desktopBannedExt their drivers; the AWS SDK only the S3 provider links.
// serverBanned and helperBanned enforce the dual exclusions for cmd/server
// (never links Wails) and cmd/sandbox-helper (never links sandbox drivers or Wails).
var (
	desktopBanned    = []string{"store/pg", redisBus, "blob/s3", "identity/builtin", "identity/oidc", "environment/sandbox/docker", "environment/sandbox/e2b"}
	desktopBannedExt = []string{"github.com/jackc/pgx/v5", goRedis, "github.com/aws/aws-sdk-go-v2", goJose, dockerSDK}
	serverBanned     = []string{"host/hostui/wails"}
	serverBannedExt  = []string{wailsSDK}
	helperBanned     = []string{"environment/sandbox/docker", "environment/sandbox/e2b", "host/hostui/wails"}
	helperBannedExt  = []string{dockerSDK, wailsSDK}
)

const wailsSDK = "github.com/wailsapp/wails/v3"

// dockerSDK is the Docker client the sandbox provider runs on; only
// cmd/server links it.
const dockerSDK = "github.com/moby/moby"

// redisBus is the Redis hint bus provider and goRedis its client. Only
// cmd/server links them; it uses them only when configured.
const redisBus, goRedis = "store/hintbus/redisbus", "github.com/redis/go-redis/v9"

// miniredis is the in-process Redis tests run the bus on.
const miniredis = "github.com/alicebob/miniredis/v2"

// goJose verifies the oidc provider's tokens; only server-side packages
// link it.
const goJose = "github.com/go-jose/go-jose/v4"

func formProviderRoot(p string) (string, bool) {
	for _, f := range formProviders {
		if hasPrefixPath(p, f) {
			return f, true
		}
	}
	return "", false
}

// rule1 is the layering: across contexts an import goes only to a lower
// layer, and only to that context's app or domain; an L0 package imports
// only L0 outside its own directory; inside a context, app
// and domain never import its data or entry packages. store/query, the
// SQL surface of a store handle, is for data layers only. store/hintbus is
// for the store's providers and the composition root: its Publish would
// let a context send a Hint outside the Tx that commits it.
func rule1(m *module) []string {
	var out []string
	for p, pk := range m.pkgs {
		for im := range pk.prod {
			if !im.internal || im.path == p {
				continue
			}
			if why := edge(p, im.path); why != "" {
				out = append(out, fmt.Sprintf("rule 1: %s -> %s: %s", show(p), show(im.path), why))
			}
		}
		if unit(p) == "identity" {
			for im := range pk.test {
				if !im.internal || im.path == p || !layers.Known(im.path) || layerOf(im.path) == 0 {
					continue
				}
				out = append(out, fmt.Sprintf("rule 1: %s (test) -> %s: L0 identity tests import L%d", show(p), show(im.path), layerOf(im.path)))
			}
		}
	}
	return out
}

func edge(from, to string) string {
	switch {
	case strings.HasPrefix(to, "cmd/") || to == "archtest" || to == "":
		return "binaries, archtest and the root are never imported"
	case hasPrefixPath(to, "store/hintbus") && unit(from) != "store" && !composition(from) && !testOnly(from):
		return "only store providers and the composition root reach the hint bus; contexts use store.Hints"
	case top(from) == "e2e" && e2eDirectDBImport(to):
		return "e2e observes the server through public interfaces, not direct database or data-layer imports"
	case !layered(from) || !layered(to):
		return ""
	case to == "store/query" && role(from) != "data" && unit(from) != "store":
		return "only a data layer runs SQL"
	case composition(from):
		return ""
	case unit(from) == unit(to):
		if role(from) == "l0" && (role(to) == "app" || role(to) == "data" || role(to) == "entry") {
			return "l0 imports its own " + role(to)
		}
		if (role(from) == "app" || role(from) == "domain") && (role(to) == "data" || role(to) == "entry") {
			return role(from) + " imports its own " + role(to)
		}
		if role(from) == "domain" && role(to) == "app" {
			return "domain imports its own app"
		}
		return ""
	case layerOf(from) == 0 && layerOf(to) == 0:
		if role(to) == "app" || role(to) == "data" || role(to) == "entry" {
			return "L0 imports another L0 unit's " + role(to)
		}
		return ""
	case layerOf(from) == 0 && layerOf(to) != 0, layerOf(to) >= layerOf(from) && layerOf(from) != 0:
		return fmt.Sprintf("L%d imports L%d", layerOf(from), layerOf(to))
	case !exported(to):
		return "only another context's app and domain are imported"
	}
	return ""
}

// rule2: domain packages and the pure language packages reach no eino and
// no third-party package, transitively.
func rule2(m *module) []string {
	var out []string
	for p := range m.pkgs {
		if role(p) != "domain" && !pureLanguage(p) || testOnly(p) {
			continue
		}
		for _, e := range reach(m, p).ext {
			out = append(out, fmt.Sprintf("rule 2: %s reaches %s", show(p), e))
		}
	}
	return out
}

// pureLanguage are the L0 packages written in plain Go.
func pureLanguage(p string) bool {
	return slices.Contains([]string{"kernel", "runevent", "tool", "msg/wire", "resourceuri", "obs", "obs/otlp", "obs/pprof"}, p)
}

// einoPkgs are the packages that import eino in production code (rule 3):
// the language that is written over eino, model's calls, run's loop over
// eino's model/schema types, and the tools implemented as eino tools. memory's
// and monitor's tools are eino's too.
var einoPkgs = []string{
	"msg", "toolrt", "model/app", "model/app/media",
	"model/data/protocol", "model/data/protocol/codec", "model/data/protocol/pureimage",
	"model/data/protocol/chat", "model/data/protocol/responses",
	"model/data/protocol/anthropic", "model/data/protocol/gemini",
	"run/app/loop",
	"tools/app", "tools/app/toolbase", "tools/app/webtool", "tools/app/envtool",
	"tools/app/shelltool", "tools/app/fstool", "tools/app/imagetool",
	"inbox/tool", "agent/skilltool", "run/delegatetool",
	"monitor/tool", "titles/app", "titles/tool",
}

// thirdParty are the other third-party packages production code imports,
// and where (rule 3).
var thirdParty = map[string][]string{
	"host/wire":    {"golang.org/x/net/http/httpproxy"},
	"agent/app":    {"gopkg.in/yaml.v3"},
	"store/pg":     {"github.com/jackc/pgx/v5"},
	"store/sqlite": {"modernc.org/sqlite"},
	"cmd/server":   {"gopkg.in/yaml.v3"},
	// The S3 provider is written on the SDK's client and signer.
	"blob/s3": {"github.com/aws/aws-sdk-go-v2", "github.com/aws/smithy-go"},
	// FitImage and ProbeImage decode WebP images with x/image/webp.
	"files/app": {"golang.org/x/image/webp"},
	// WebFetch reads HTML with the x/net tokenizer; the cloud transfers
	// bound their requests and memory with x/sync's group and weighted
	// semaphore.
	"tools/app/webtool": {"golang.org/x/net/html"},
	"tools/app/fstool":  {"golang.org/x/sync"},
	// Each wire-protocol adapter subpackage owns only its vendor SDK; the
	// shared codec, pureimage, and root protocol packages import none.
	"model/data/protocol/openaihttp": {"github.com/openai/openai-go/v3"},
	"model/data/protocol/chat":       {"github.com/openai/openai-go/v3"},
	"model/data/protocol/responses":  {"github.com/openai/openai-go/v3"},
	"model/data/protocol/anthropic":  {"github.com/anthropics/anthropic-sdk-go"},
	"model/data/protocol/gemini":     {"google.golang.org/genai"},
	// Tool parameters close their objects on eino's JSON Schema type.
	"toolrt": {"github.com/eino-contrib/jsonschema"},
	// The Redis hint bus is written on go-redis.
	redisBus: {goRedis},
	// The OIDC provider and its fake issuer sign and verify JWTs; the
	// provider runs the code and refresh grants with oauth2.
	"identity/oidc":          {goJose, "golang.org/x/oauth2"},
	"identity/oidc/oidctest": {goJose},
	// The Docker sandbox is written on the Docker client and its API types.
	"environment/sandbox/docker": {dockerSDK, "github.com/opencontainers/image-spec", "github.com/containerd/errdefs"},
	// The container terminal WebSocket is served with gorilla's.
	"environment/wsterm": {"github.com/gorilla/websocket"},
	// Preview proxy verifies distinct eTLD+1 domain separation via publicsuffix.
	"environment/previewproxy": {"golang.org/x/net/publicsuffix"},
	// The daemon WebSocket and the outbound client transport that dials it;
	// wsclient locks its shared pairing dir on Windows through x/sys, and
	// cmd/mochy checks elevation through x/sys on Windows and logs through
	// tint after asking x/term.
	"machine/ws":                 {"github.com/gorilla/websocket"},
	"machine/transport/wsclient": {"github.com/gorilla/websocket", "golang.org/x/sys/windows", "github.com/Microsoft/go-winio"},
	"cmd/mochy":                  {"golang.org/x/sys/windows", "github.com/lmittmann/tint", "golang.org/x/term"},
	// The executor's job objects, pseudoconsoles and named pipes on Windows.
	"machine/hostexec":      {"golang.org/x/sys/windows"},
	"machine/app/localroot": {"golang.org/x/sys/windows"},
	// State-directory instance locking and per-user named-pipe control channel on Windows.
	"host/data": {"golang.org/x/sys/windows", "github.com/Microsoft/go-winio"},
	// The desktop's windows, tray and quit run on Wails, and so does its host
	// screen provider; keeping the system awake and remembering the window's
	// frame use Objective-C/GTK4 without cgo on macOS/Linux and Win32/registry APIs on Windows.
	"cmd/desktop":       {wailsSDK, "github.com/ebitengine/purego", "golang.org/x/sys/windows"},
	"host/hostui/wails": {wailsSDK},
}

// testThirdParty are the third-party packages a package's tests import
// beyond its production ones: the in-process Redis the bus runs on in its
// own tests, the server's smoke test and the two-server e2e; getsid for
// hostexec's session test, which syscall has on darwin only.
var testThirdParty = map[string][]string{redisBus: {miniredis}, "cmd/server": {miniredis}, "e2e": {miniredis},
	"machine/hostexec": {"golang.org/x/sys/unix"}, "cmd/mochy": {"github.com/gorilla/websocket"}}

const eino = "github.com/cloudwego/eino"

// isEino: eino itself; eino-ext, which nothing uses, is any third party.
func isEino(p string) bool { return hasPrefixPath(p, eino) }

// rule3: eino only in einoPkgs, other third-party code only where
// thirdParty names it. Tests may also use eino and the drivers their
// package uses; no assertion or mocking library.
func rule3(m *module) []string {
	var out []string
	for p, pk := range m.pkgs {
		for im := range pk.prod {
			if !im.internal && !isStdlib(im.path) && !thirdPartyOK(p, im.path) {
				out = append(out, fmt.Sprintf("rule 3: %s imports %s", show(p), im.path))
			}
		}
		for im := range pk.test {
			if !im.internal && !isStdlib(im.path) && !isEino(im.path) && !thirdPartyOK(p, im.path) &&
				!slices.ContainsFunc(testThirdParty[p], func(x string) bool { return hasPrefixPath(im.path, x) }) {
				out = append(out, fmt.Sprintf("rule 3: %s (test) imports %s", show(p), im.path))
			}
		}
	}
	return out
}

func thirdPartyOK(p, ext string) bool {
	if isEino(ext) {
		return slices.Contains(einoPkgs, p) || testOnly(p)
	}
	ok := func(prefix string) bool { return hasPrefixPath(ext, prefix) }
	if slices.ContainsFunc(thirdParty[p], ok) {
		return true
	}
	// store/storetest/matrix opens the PG test server with the driver.
	return p == "store/storetest/matrix" && ok("github.com/jackc/pgx/v5")
}

// rule4: the providers chosen per deployment form are imported only by
// cmd (or within the provider itself and same-unit test-only harnesses), and
// each binary links none of its banned providers or third-party drivers.
func rule4(m *module) []string {
	var out []string
	for p, pk := range m.pkgs {
		for im := range pk.prod {
			if !im.internal {
				continue
			}
			if root, ok := formProviderRoot(im.path); ok &&
				top(p) != "cmd" &&
				!hasPrefixPath(p, root) &&
				!(testOnly(p) && unit(p) == unit(root)) {
				out = append(out, fmt.Sprintf("rule 4: %s imports %s; only cmd picks a provider", show(p), im.path))
			}
		}
	}
	checkBinary := func(bin string, bannedPkgs, bannedExt []string) {
		if _, ok := m.pkgs[bin]; !ok {
			return
		}
		r := reach(m, bin)
		for _, p := range r.pkgs {
			if slices.ContainsFunc(bannedPkgs, func(b string) bool { return hasPrefixPath(p, b) }) {
				out = append(out, "rule 4: "+bin+" links "+p)
			}
		}
		for _, e := range r.ext {
			if slices.ContainsFunc(bannedExt, func(b string) bool { return hasPrefixPath(e, b) }) {
				out = append(out, "rule 4: "+bin+" links "+e)
			}
		}
	}
	checkBinary("cmd/desktop", desktopBanned, desktopBannedExt)
	checkBinary("cmd/server", serverBanned, serverBannedExt)
	checkBinary("cmd/sandbox-helper", helperBanned, helperBannedExt)
	return out
}

// rule5: a test-only package is imported only by tests and by other
// test-only packages.
func rule5(m *module) []string {
	var out []string
	for p, pk := range m.pkgs {
		if testOnly(p) {
			continue
		}
		for im := range pk.prod {
			if im.internal && testOnly(im.path) {
				out = append(out, fmt.Sprintf("rule 5: %s imports test-only %s", show(p), im.path))
			}
		}
	}
	return out
}

// unlayered are the top-level directories outside the layer table, each
// with why. Everything in them is test-only, so no production code can
// hide from the layer rule there.
var unlayered = map[string]string{
	"archtest": "these checks; _test.go files only",
	"e2e":      "the binaries' end-to-end tests",
	"testkit":  "test kits: fakes, the fake upstream, this layer table",
}

// ruleLayers: every top-level directory has a layer or is in unlayered.
// One that has neither would escape rule 1, its cycles and the clock rule.
func ruleLayers(m *module) []string {
	tops := map[string]bool{}
	for p := range m.pkgs {
		if p != "" && !layers.Known(p) {
			tops[top(p)] = true
		}
	}
	var out []string
	for _, d := range sortedKeys(tops) {
		if _, ok := unlayered[d]; !ok {
			out = append(out, fmt.Sprintf("layers: %s has no layer; add it to testkit/layers (or, for test-only code, to unlayered)", d))
		}
	}
	return out
}

// standalone are packages that implement a public protocol for any
// program: they and their tests import only the standard library and
// their own directory subtree, so they can leave the module as they are.
var standalone = []string{"run/agui"}

// rule6: a standalone package imports nothing beyond the standard library
// and its own directory subtree.
func rule6(m *module) []string {
	var out []string
	for p, pk := range m.pkgs {
		root := ""
		for _, s := range standalone {
			if hasPrefixPath(p, s) {
				root = s
				break
			}
		}
		if root == "" {
			continue
		}
		for _, imps := range []map[imp]bool{pk.prod, pk.test} {
			for im := range imps {
				if im.internal && !hasPrefixPath(im.path, root) || !im.internal && !isStdlib(im.path) {
					out = append(out, fmt.Sprintf("rule 6: %s imports %s; it is standalone", p, show(im.path)))
				}
			}
		}
	}
	return out
}

// e2eDirectDBImport reports whether internal package p gives internal/e2e
// direct database or repository access rather than going through public
// interfaces. Test-only support packages (such as store/storetest/matrix or
// model/data/protocol/prefixtest) are excluded.
func e2eDirectDBImport(p string) bool {
	if testOnly(p) {
		return false
	}
	return p == "store/query" ||
		hasPrefixPath(p, "store/pg") ||
		hasPrefixPath(p, "store/sqlite") ||
		role(p) == "data"
}

// e2eQueryAllow ratchets the existing internal/e2e test files that still
// import store/query, store/pg, store/sqlite, or */data, recording each file's
// role so it only shrinks: adding any direct DB/data import to another e2e
// file fails, and removing all such imports from a listed file without
// deleting its entry here fails as well.
var e2eQueryAllow = map[string]string{
	"dbfault_test.go":         "centralized DB fault/seed fixture (corrupt key_payload, delete session, seed legacy or ahead schema)",
	"firstattempt_test.go":    "named exception until first-attempt placement has a public observation surface",
	"machine_channel_test.go": "named exception: reads exact target channel's model_channel_failures.failed_at until channel health exposes a public surface",
}

// ruleE2EQuery forbids internal/e2e test files from importing store/query,
// store/pg, store/sqlite, or */data outside allow, and flags stale entries in
// allow whose file no longer carries any direct DB/data import.
func ruleE2EQuery(m *module, allow map[string]string) []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range sortedKeys(m.pkgs) {
		if top(p) != "e2e" {
			continue
		}
		pk := m.pkgs[p]
		for _, file := range sortedKeys(pk.testFiles) {
			var forbidden []string
			for im := range pk.testFiles[file] {
				if im.internal && e2eDirectDBImport(im.path) {
					forbidden = append(forbidden, im.path)
				}
			}
			if len(forbidden) == 0 {
				continue
			}
			sort.Strings(forbidden)
			key := file
			if p != "e2e" {
				key = strings.TrimPrefix(p, "e2e/") + "/" + file
			}
			seen[key] = true
			if _, ok := allow[key]; !ok {
				for _, bad := range forbidden {
					out = append(out, fmt.Sprintf("rule e2e-query: %s/%s imports %s; e2e observes the server through public interfaces", p, file, bad))
				}
			}
		}
	}
	for _, key := range sortedKeys(allow) {
		if !seen[key] {
			out = append(out, fmt.Sprintf("rule e2e-query: allowlist entry %s no longer imports store/query, store/pg, store/sqlite, or */data; remove it", key))
		}
	}
	sort.Strings(out)
	return out
}

// check is every rule's violations, sorted.
func check(m *module) []string {
	out := append(rule1(m), unitCycles(m)...)
	out = append(out, ruleLayers(m)...)
	out = append(out, rule2(m)...)
	out = append(out, rule3(m)...)
	out = append(out, rule4(m)...)
	out = append(out, rule5(m)...)
	out = append(out, rule6(m)...)
	sort.Strings(out)
	return out
}
