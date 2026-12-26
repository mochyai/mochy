package toolbase

import (
	"strings"

	"github.com/mochyai/mochy/internal/execenv"
)

// cloudWorldPrefix distinguishes a cloud-space FileState.World ("space:<id>")
// from an execenv.World Ref ("<provider>:<handle>").
const cloudWorldPrefix = "space:"

// CloudWorldKey formats a cloud-space FileState.World key.
func CloudWorldKey(spaceID string) string { return cloudWorldPrefix + spaceID }

// IsCloudWorld reports whether world names a cloud File Space rather than an execenv.World.
func IsCloudWorld(world string) bool { return strings.HasPrefix(world, cloudWorldPrefix) }

// WorldKey names a world in a FileState: the Ref that reopens it, or ""
// for a world that is not addressable.
func WorldKey(w execenv.World) string {
	r := w.Ref()
	if r == (execenv.Ref{}) {
		return ""
	}
	return r.Provider + ":" + r.Handle
}

// RefOf parses a WorldKey; provider ids hold no colon.
func RefOf(key string) (execenv.Ref, bool) {
	p, h, ok := strings.Cut(key, ":")
	return execenv.Ref{Provider: p, Handle: h}, ok
}
