package archtest

import (
	"strings"

	"github.com/mochyai/mochy/internal/testkit/layers"
)

func top(p string) string {
	t, _, _ := strings.Cut(p, "/")
	return t
}

// hasPrefixPath: p is prefix or a package under it.
func hasPrefixPath(p, prefix string) bool {
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

// isStdlib: a stdlib path has no dot in its first element.
func isStdlib(path string) bool { return !strings.Contains(top(path), ".") }

func show(p string) string {
	if p == "" {
		return "(root)"
	}
	return p
}

func unit(p string) string { return layers.Unit(p) }

func layerOf(p string) int { return layers.Of(p) }

// testOnlyPrefixes lists the exact package-root prefixes that hold test-only
// code (contract suites, fakes, test kits, e2e, archtest). Matching explicit
// prefixes rather than a "*test" suffix ensures a production package such as
// "latest" or "attest" can never escape layering, clock, or typed rules.
// Mirror this list in scripts/guard/ratchet.conf (TEST_SUPPORT_RE).
var testOnlyPrefixes = []string{
	"agent/contracttest",
	"archtest",
	"blob/blobtest",
	"e2e",
	"egress/egresstest",
	"environment/sandbox/docker/dockertest",
	"execenv/execenvtest",
	"execenv/fake",
	"host/wiretest",
	"identity/identitytest",
	"identity/oidc/oidctest",
	"kernel/clocktest",
	"kernel/logicalclock",
	"machine/machinetest",
	"model/app/credtest",
	"model/data/protocol/prefixtest",
	"run/agui/aguitest",
	"store/storetest",
	"testkit",
	"toolrt/taskstoptest",
	"toolrt/toolrttest",
	"tools/app/apptest",
	"tools/web/webtest",
	"work/worktest",
}

// testOnly reports whether p sits under an explicit test-only package prefix.
func testOnly(p string) bool {
	for _, prefix := range testOnlyPrefixes {
		if hasPrefixPath(p, prefix) {
			return true
		}
	}
	return false
}

// layered reports whether p takes part in the layer rule. The test kits
// and test-only directories sit outside the layers.
func layered(p string) bool { return layers.Known(p) && !testOnly(p) }

// composition is the composition root: host and the binaries construct and
// wire every context and may import any of their packages.
func composition(p string) bool { return unit(p) == "host" }

// role is what a package is to its context: "domain", "app", "data" (the
// data layer, which alone runs SQL) or "entry" (everything else: workers,
// HTTP, job handlers, registered tools, run's transactions). Foundational L0
// roots/utility packages and the store engine itself are "l0"; structured L0
// capabilities (identity, egress) keep their subpackage roles so SQL
// ownership, domain purity, internal layering, hard bans and e2e data bans
// apply unchanged.
func role(p string) string {
	if p == "tools/web" {
		// tools' own Web port (seam 07): an interface package like a domain.
		return "domain"
	}
	if layerOf(p) == 0 {
		t := top(p)
		if t == "store" || !strings.Contains(p, "/") {
			return "l0"
		}
		if t != "identity" && t != "egress" {
			return "l0"
		}
	}
	_, rest, _ := strings.Cut(p, "/")
	switch seg, _, _ := strings.Cut(rest, "/"); seg {
	case "domain":
		return "domain"
	case "app":
		return "app"
	case "data":
		return "data"
	}
	return "entry"
}

// exported is what other contexts may import of p's context: its app and
// domain packages, and the L0 packages.
func exported(p string) bool {
	r := role(p)
	return r == "l0" || r == "app" || r == "domain"
}
