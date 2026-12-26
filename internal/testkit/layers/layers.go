// Package layers is the context layer table of 05-layout 2.4 that archtest
// checks import edges against. Paths are module-relative.
package layers

import "strings"

// table numbers every top-level directory. The identity definition package is
// L0; the rest of that directory is the L3 identity context (see Of). egress
// is L0 throughout: its machine sender lives in machine/egress. inbox sits
// above execution because a question's conclusion ends its question execution;
// environment reads approvals from inbox, and tools uses both. memory sits
// above run: it reacts to a run's end and reads run's kinds. monitor sits
// above run too: it wakes a branch through run's notices and finds a
// sub-agent's conversation through run's lineage, and run's tools do not know it.
var table = map[string]int{
	"kernel": 0, "agui": 0, "runevent": 0, "tool": 0, "msg": 0, "inject": 0, "toolrt": 0,
	"store": 0, "blob": 0, "execenv": 0, "hostui": 0, "resourceuri": 0, "httpkit": 0, "obs": 0, "netguard": 0, "egress": 0,
	"work": 1, "activity": 1,
	"execution": 2, "files": 2, "usage": 2, "machine": 2,
	"conversation": 3, "identity": 3, "inbox": 3,
	"environment": 4, "model": 4,
	"tools":   5,
	"agent":   6,
	"run":     7,
	"capture": 8, "memory": 8, "monitor": 8, "titles": 8,
	"host": 9, "cmd": 9,
}

func top(p string) string {
	t, _, _ := strings.Cut(p, "/")
	return t
}

// Known reports whether p's top-level directory has a layer.
func Known(p string) bool {
	_, ok := table[top(p)]
	return ok
}

// Of is the layer of p.
func Of(p string) int {
	if p == "identity" {
		return 0
	}
	return table[top(p)]
}

// Unit is what "same context" means for layering: the top-level directory,
// with cmd and host forming one delivery unit. The identity root is a unit
// of its own: it is the L0 definition package every context imports for
// the principal, so it is no part of the identity context, as Of already
// says. Otherwise a context importing it and an identity package importing
// that context would read as a cycle. The egress root stays in its unit:
// it imports egress/domain, which the same-unit rule allows.
func Unit(p string) string {
	switch t := top(p); {
	case p == "identity":
		return IdentityDef
	case t == "cmd":
		return "host"
	default:
		return t
	}
}

// IdentityDef is the unit of the identity definition package.
const IdentityDef = "identity-def"
