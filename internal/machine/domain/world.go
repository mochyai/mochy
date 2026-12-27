package domain

import (
	"net/url"
	"strings"

	"github.com/mochyai/mochy/internal/kernel"
)

// WorldProvider is the execenv provider of every world a machine serves.
const WorldProvider = "machine"

// WorldHandle is the handle of world key, incarnation inc, that machine
// serves owner: the four parts path-escaped and joined by "/", so the
// owner and machine always lead it.
func WorldHandle(owner kernel.OwnerID, machine kernel.MachineID, key, inc string) string {
	parts := []string{string(owner), string(machine), key, inc}
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

// WorldKeyPrefix returns the "<provider>:<escaped-owner>/<escaped-machine>/"
// prefix shared by every WorldKey served by machine for owner.
func WorldKeyPrefix(owner kernel.OwnerID, machine kernel.MachineID) string {
	return WorldProvider + ":" + url.PathEscape(string(owner)) + "/" + url.PathEscape(string(machine)) + "/"
}
